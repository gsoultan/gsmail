package smtp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"net/textproto"
	"strconv"
	"time"

	"github.com/gsoultan/gsmail"
	"github.com/gsoultan/gsmail/internal/netx"
)

// ioTimeout bounds how long the server may stay silent during any single read
// or write. RFC 5321 section 4.5.3.2 recommends client timeouts of 2 to 10
// minutes per command; the longest (waiting for the reply to the final "." of
// DATA, while the server scans the message) is used for all of them. Without
// it a server that accepts the connection and never answers holds the caller,
// and a pooled connection's NOOP health check, forever.
const ioTimeout = 10 * time.Minute

// Sender represents the SMTP server configuration and implements the Sender interface.
//
// A Sender is safe for concurrent use, but its fields are not: they are read
// on every Send, so changing one while a send is in flight is a data race.
// Configure it fully before first use. SetRetryConfig is the exception and may
// be called at any time.
type Sender struct {
	gsmail.BaseProvider
	Host               string
	Port               int
	Username           string
	Password           string
	SSL                bool
	InsecureSkipVerify bool
	Pool               *Pool

	// Modern auth
	AuthMethod        gsmail.AuthMethod
	TokenSource       gsmail.TokenSource // provides OAuth2 bearer token when AuthMethod is XOAUTH2 or OAUTHBEARER
	AllowInsecureAuth bool               // allow AUTH without TLS (NOT recommended); default false

	// Deliverability
	DKIMConfig *gsmail.DKIMOptions

	// TLS configuration (optional).
	//
	// CipherSuites restricts the TLS 1.2 (and below) cipher suites. Leave it
	// nil to use Go's default set, which is maintained upstream and is the
	// right choice unless you have a specific compliance requirement. Go does
	// not allow TLS 1.3 suites to be configured.
	CipherSuites []uint16
	// MinVersion is the minimum TLS version. 0 uses DefaultMinTLSVersion
	// (TLS 1.2). Setting TLS 1.0 or 1.1 is a downgrade; both are deprecated
	// by RFC 8996.
	MinVersion uint16
	// MaxVersion is the maximum TLS version; 0 means no limit (allows TLS 1.3).
	MaxVersion uint16
}

// NewSender creates a new SMTP provider.
func NewSender(host string, port int, username, password string, ssl bool) *Sender {
	return &Sender{
		Host:               host,
		Port:               port,
		Username:           username,
		Password:           password,
		SSL:                ssl,
		InsecureSkipVerify: false,
	}
}

// UseOAuth configures the sender to use OAuth2 with the specified method and token source.
func (p *Sender) UseOAuth(method gsmail.AuthMethod, ts gsmail.TokenSource) {
	p.AuthMethod = method
	p.TokenSource = ts
}

// DefaultMinTLSVersion is the minimum TLS version used when MinVersion is 0.
//
// TLS 1.0 and 1.1 are deprecated by RFC 8996 and Go's own client default is
// TLS 1.2; pinning anything lower would be a downgrade from the standard
// library, not a hardening measure.
const DefaultMinTLSVersion = tls.VersionTLS12

// tlsConfig returns a TLS configuration.
//
// CipherSuites is left nil unless the caller sets it, so the suite list tracks
// the Go standard library rather than a hand-maintained copy that silently
// goes stale. Note that Go only honours CipherSuites for TLS 1.2 and below;
// TLS 1.3 suites are not configurable.
func (p *Sender) tlsConfig(serverName string) *tls.Config {
	minVer := p.MinVersion
	if minVer == 0 {
		minVer = DefaultMinTLSVersion
	}
	return &tls.Config{
		ServerName:         serverName,
		MinVersion:         minVer,
		MaxVersion:         p.MaxVersion,
		CipherSuites:       p.CipherSuites,
		InsecureSkipVerify: p.InsecureSkipVerify,
	}
}

// Send sends an email using the SMTP configuration.
func (p *Sender) Send(ctx context.Context, email gsmail.Email) error {
	addr := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))

	// Collect the envelope recipients — the addresses given in RCPT TO, which
	// are not necessarily the addresses the message says it is addressed to.
	//
	// An explicit Envelope replaces the derived list rather than adding to it,
	// so a caller rendering one copy per recipient can still show the whole Cc
	// list in the headers without delivering a copy to every Cc address for
	// every recipient. See gsmail.Email.Envelope.
	var recipients []string
	if len(email.Envelope) > 0 {
		recipients = append(recipients, email.Envelope...)
	} else {
		recipients = make([]string, 0, len(email.To)+len(email.Cc)+len(email.Bcc))
		recipients = append(recipients, email.To...)
		recipients = append(recipients, email.Cc...)
		recipients = append(recipients, email.Bcc...)
	}
	if len(recipients) == 0 {
		return gsmail.NonRetryable(fmt.Errorf("smtp: message has no recipients"))
	}

	// The message is rendered once, outside the retry loop, so every attempt
	// carries the same Date and Message-ID. WithMessage propagates a render
	// failure (an invalid header name, a pinned Content-Type that conflicts
	// with a multipart body) instead of sending a truncated message.
	return gsmail.WithMessage(email, func(msg []byte) error {
		if p.DKIMConfig != nil {
			signed, err := gsmail.SignDKIM(msg, *p.DKIMConfig)
			if err != nil {
				return gsmail.NonRetryable(fmt.Errorf("dkim sign: %w", err))
			}
			msg = signed
		}

		return gsmail.Retry(ctx, p.GetRetryConfig(), func() error {
			if p.Pool != nil {
				client, err := p.Pool.Get(ctx)
				if err != nil {
					return err
				}
				err = p.sendOnClient(ctx, client, email.From, recipients, msg)
				p.Pool.Put(client, err)
				return err
			}

			// Build auth on demand so a rotating token is refreshed per attempt.
			var auth smtp.Auth
			var isOAuth bool
			if p.AuthMethod == gsmail.AuthXOAUTH2 || p.AuthMethod == gsmail.AuthOAUTHBEARER {
				isOAuth = true
				if p.TokenSource == nil {
					return gsmail.NonRetryable(fmt.Errorf("oauth2 token source is nil"))
				}
				tok, err := p.TokenSource(ctx)
				if err != nil {
					return fmt.Errorf("token source: %w", err)
				}
				if p.AuthMethod == gsmail.AuthXOAUTH2 {
					auth = gsmail.NewXOAUTH2Auth(p.Username, tok)
				} else {
					auth = gsmail.NewOAuthBearerAuth(p.Username, tok)
				}
			} else if p.Username != "" {
				auth = smtp.PlainAuth("", p.Username, p.Password, p.Host)
			}

			if p.SSL {
				return p.sendWithSSL(ctx, addr, auth, email.From, recipients, msg)
			}

			return p.sendPlain(ctx, addr, auth, email.From, recipients, msg, isOAuth)
		})
	})
}

// EnablePool enables the connection pool with the given configuration.
func (p *Sender) EnablePool(config PoolConfig) {
	p.Pool = NewPool(config, func(ctx context.Context) (*smtp.Client, error) {
		addr := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
		host, client, conn, err := p.dial(ctx, addr, p.SSL)
		if err != nil {
			return nil, err
		}
		// Bound the handshake below by ctx, then release the connection from
		// it: a pooled connection outlives the Get that created it.
		stop := conn.Bind(ctx)
		client, err = p.setupPooled(ctx, host, client)
		if !stop() && err == nil {
			// ctx ended just as setup finished and has already poisoned the
			// connection; do not hand a dead client to the pool.
			_ = client.Close()
			err = ctx.Err()
		}
		if err != nil {
			return nil, netx.ContextError(ctx, err)
		}
		return client, nil
	})
}

// setupPooled runs STARTTLS and AUTH on a freshly dialled pooled connection.
// It closes client on failure.
func (p *Sender) setupPooled(ctx context.Context, host string, client *smtp.Client) (*smtp.Client, error) {
	// Handle STARTTLS if not using SSL and it's supported
	tlsOn := p.SSL
	if !p.SSL {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(p.tlsConfig(host)); err != nil {
				_ = client.Close()
				return nil, fmt.Errorf("starttls: %w", err)
			}
			tlsOn = true
		}
	}

	// Authenticate if configured
	var auth smtp.Auth
	if p.AuthMethod == gsmail.AuthXOAUTH2 || p.AuthMethod == gsmail.AuthOAUTHBEARER {
		if !tlsOn && !p.AllowInsecureAuth {
			_ = client.Close()
			return nil, fmt.Errorf("oauth2 requires TLS; enable SSL/STARTTLS or AllowInsecureAuth for testing")
		}
		if p.TokenSource == nil {
			_ = client.Close()
			return nil, fmt.Errorf("oauth2 token source is nil")
		}
		tok, err := p.TokenSource(ctx)
		if err != nil {
			_ = client.Close()
			return nil, fmt.Errorf("token source: %w", err)
		}
		if p.AuthMethod == gsmail.AuthXOAUTH2 {
			auth = gsmail.NewXOAUTH2Auth(p.Username, tok)
		} else {
			auth = gsmail.NewOAuthBearerAuth(p.Username, tok)
		}
	} else if p.Username != "" {
		auth = smtp.PlainAuth("", p.Username, p.Password, host)
	}

	if auth != nil {
		if ok, _ := client.Extension("AUTH"); !ok {
			_ = client.Close()
			return nil, fmt.Errorf("smtp server does not support AUTH")
		}
		if err := client.Auth(auth); err != nil {
			_ = client.Close()
			return nil, classify(fmt.Errorf("smtp auth: %w", err))
		}
	}

	return client, nil
}

// Close closes the connection pool if it is enabled.
func (p *Sender) Close() error {
	if p.Pool != nil {
		return p.Pool.Close()
	}
	return nil
}

// PoolStats returns the current statistics of the connection pool, if enabled.
func (p *Sender) PoolStats() (Stats, error) {
	if p.Pool == nil {
		return Stats{}, fmt.Errorf("pool not enabled")
	}
	return p.Pool.Stats(), nil
}

// Ping checks the connection to the SMTP server.
func (p *Sender) Ping(ctx context.Context) error {
	return gsmail.Retry(ctx, p.GetRetryConfig(), func() error {
		addr := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
		_, client, conn, err := p.dial(ctx, addr, p.SSL)
		if err != nil {
			return err
		}
		defer client.Close()
		defer conn.Bind(ctx)()

		if err := client.Noop(); err != nil {
			return netx.ContextError(ctx, fmt.Errorf("smtp noop: %w", err))
		}

		return netx.ContextError(ctx, client.Quit())
	})
}

// classify marks a permanently failed SMTP command as non-retryable.
//
// The reply code is the protocol's own retry classification: RFC 5321 defines
// 4xx as "transient, try again" and 5xx as "permanent, do not". Without this
// every 550 was retried four times, which is not just wasted work -- repeated
// deliveries to an address the receiver has already rejected are a
// deliverability signal counted against the sender.
//
// This mirrors what HTTPError does for the API-backed providers.
func classify(err error) error {
	if err == nil {
		return nil
	}
	var proto *textproto.Error
	if errors.As(err, &proto) && proto.Code >= 500 && proto.Code < 600 {
		return gsmail.NonRetryable(err)
	}
	return err
}

func (p *Sender) sendOnClient(ctx context.Context, client *smtp.Client, from string, to []string, msg []byte) error {
	f, _ := gsmail.ParseEmailAddress(from)
	if f != nil {
		from = f.Address
	}

	if err := client.Mail(from); err != nil {
		return refused(ctx, fmt.Errorf("smtp mail from: %w", err))
	}

	for _, t := range to {
		rcpt := t
		if a, _ := gsmail.ParseEmailAddress(t); a != nil {
			rcpt = a.Address
		}
		if err := client.Rcpt(rcpt); err != nil {
			return refused(ctx, fmt.Errorf("smtp rcpt to %s: %w", t, err))
		}
	}

	return p.writeData(ctx, client, msg)
}

func (p *Sender) writeData(ctx context.Context, client *smtp.Client, msg []byte) error {
	// What smtp.Client.Data does, written out because it throws away the
	// server's final reply, which is where the queue id is.
	id, err := client.Text.Cmd("DATA")
	if err == nil {
		client.Text.StartResponse(id)
		_, _, err = client.Text.ReadResponse(354)
		client.Text.EndResponse(id)
	}
	if err != nil {
		return refused(ctx, fmt.Errorf("smtp data: %w", err))
	}

	w := client.Text.DotWriter()
	if _, err = w.Write(msg); err != nil {
		_ = w.Close()
		return fmt.Errorf("write message: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("close data writer: %w", err)
	}
	code, text, err := client.Text.ReadResponse(250)
	if err != nil {
		return refused(ctx, fmt.Errorf("close data writer: %w", err))
	}
	gsmail.RecordReply(ctx, gsmail.Reply{Provider: "smtp", StatusCode: code, Body: text})
	return nil
}

// refused classifies a failed command, and hands the server's reply to a
// caller that asked for it.
func refused(ctx context.Context, err error) error {
	var proto *textproto.Error
	if errors.As(err, &proto) {
		gsmail.RecordReply(ctx, gsmail.Reply{Provider: "smtp", StatusCode: proto.Code, Body: proto.Msg})
	}
	return classify(err)
}

func (p *Sender) authenticateAndSend(ctx context.Context, client *smtp.Client, auth smtp.Auth, from string, to []string, msg []byte) error {
	if auth != nil {
		if ok, _ := client.Extension("AUTH"); !ok {
			return fmt.Errorf("smtp server does not support AUTH")
		}
		if err := client.Auth(auth); err != nil {
			return classify(fmt.Errorf("smtp auth: %w", err))
		}
	}

	return p.sendOnClient(ctx, client, from, to, msg)
}

func (p *Sender) sendPlain(ctx context.Context, addr string, auth smtp.Auth, from string, to []string, msg []byte, requireTLS bool) error {
	host, client, conn, err := p.dial(ctx, addr, false)
	if err != nil {
		return err
	}
	defer client.Close()
	defer conn.Bind(ctx)()

	if err := p.converse(ctx, client, host, auth, from, to, msg, requireTLS); err != nil {
		return netx.ContextError(ctx, err)
	}
	return nil
}

func (p *Sender) converse(ctx context.Context, client *smtp.Client, host string, auth smtp.Auth, from string, to []string, msg []byte, requireTLS bool) error {
	var err error
	tlsOn := false
	if ok, _ := client.Extension("STARTTLS"); ok {
		if err = client.StartTLS(p.tlsConfig(host)); err != nil {
			return fmt.Errorf("starttls: %w", err)
		}
		tlsOn = true
	}

	if requireTLS && !tlsOn && !p.AllowInsecureAuth {
		return fmt.Errorf("oauth2 requires TLS; enable SSL/STARTTLS or AllowInsecureAuth for testing")
	}

	if err = p.authenticateAndSend(ctx, client, auth, from, to, msg); err != nil {
		return err
	}

	_ = client.Quit()
	return nil
}

// dial connects and reads the server greeting. The greeting is bounded by
// ctx; the returned conn is not bound to ctx afterwards, so the caller decides
// how long it serves ctx (see netx.Conn.Bind).
func (p *Sender) dial(ctx context.Context, addr string, useSSL bool) (string, *smtp.Client, *netx.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return "", nil, nil, fmt.Errorf("split host port: %w", err)
	}

	d := &net.Dialer{Timeout: 30 * time.Second}
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", nil, nil, fmt.Errorf("dial: %w", err)
	}
	// Wrapped beneath TLS, so StartTLS and implicit TLS both inherit the
	// timeout and the context binding.
	nc := netx.New(raw, ioTimeout)
	var conn net.Conn = nc

	if useSSL {
		tlsConn := tls.Client(conn, p.tlsConfig(host))
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = tlsConn.Close()
			return "", nil, nil, fmt.Errorf("tls handshake: %w", err)
		}
		conn = tlsConn
	}

	// smtp.NewClient blocks reading the 220 greeting.
	stop := nc.Bind(ctx)
	client, err := smtp.NewClient(conn, host)
	expired := !stop()
	if err != nil {
		_ = conn.Close()
		return "", nil, nil, netx.ContextError(ctx, fmt.Errorf("new smtp client: %w", err))
	}
	if expired {
		// ctx ended just after the greeting arrived and has already poisoned
		// the connection.
		_ = client.Close()
		return "", nil, nil, ctx.Err()
	}

	return host, client, nc, nil
}

func (p *Sender) sendWithSSL(ctx context.Context, addr string, auth smtp.Auth, from string, to []string, msg []byte) error {
	_, client, conn, err := p.dial(ctx, addr, true)
	if err != nil {
		return err
	}
	defer client.Close()
	defer conn.Bind(ctx)()

	if err = p.authenticateAndSend(ctx, client, auth, from, to, msg); err != nil {
		return netx.ContextError(ctx, err)
	}

	_ = client.Quit()
	return nil
}
