package pop3

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"time"

	sasl "github.com/emersion/go-sasl"
	"github.com/gsoultan/gsmail"
	"github.com/gsoultan/gsmail/internal/netx"
	gopop3 "github.com/knadh/go-pop3"
)

// Receiver represents the POP3 server configuration and implements the Receiver interface.
//
// A Receiver is safe for concurrent use, but its fields are not: they are read
// on every operation, so changing one while an operation is in flight is a
// data race. Configure it fully before first use.
type Receiver struct {
	gsmail.BaseProvider
	Host               string
	Port               int
	Username           string
	Password           string
	SSL                bool
	InsecureSkipVerify bool

	// DeleteAfterRetrieve issues DELE for each message this receiver
	// successfully retrieves and parses, so the next poll sees only new mail.
	//
	// POP3 has no server-side read state: without this, every poll returns the
	// entire mailbox again and the caller has to deduplicate forever. It is
	// off by default because deletion is not reversible -- turn it on once you
	// are sure the messages are durably handled on your side.
	//
	// Deletions are committed by QUIT. If the connection drops first the
	// server discards them, so a failure mid-poll cannot lose mail.
	DeleteAfterRetrieve bool

	// Modern auth (POP3 XOAUTH2 is not supported by this client)
	AuthMethod  gsmail.AuthMethod
	TokenSource gsmail.TokenSource

	// AllowInsecureAuth permits sending the password or OAuth token over a
	// connection without TLS. Without it both are refused, a password with
	// gsmail.ErrInsecureAuth when SSL is false. Passwords to
	// localhost are exempt. Only set it for a trusted server or in tests.
	AllowInsecureAuth bool
}

// NewReceiver creates a new POP3 receiver.
func NewReceiver(host string, port int, username, password string, ssl bool) *Receiver {
	return &Receiver{
		Host:               host,
		Port:               port,
		Username:           username,
		Password:           password,
		SSL:                ssl,
		InsecureSkipVerify: false,
	}
}

// opt builds the client configuration for the underlying POP3 library.
//
// InsecureSkipVerify is plumbed through here. It used to be declared on
// Receiver and never read, so setting it silently did nothing and a caller who
// needed it against a self-signed relay got certificate errors they could not
// turn off.
func (f *Receiver) opt() gopop3.Opt {
	return gopop3.Opt{
		Host:          f.Host,
		Port:          f.Port,
		TLSEnabled:    f.SSL,
		TLSSkipVerify: f.InsecureSkipVerify,
	}
}

const (
	// ioTimeout bounds how long the server may stay silent during a single
	// read or write. POP3 has no IDLE, so a quiet server is a stuck one.
	ioTimeout = 10 * time.Minute

	// maxMessageSize bounds a single RETR. go-pop3 buffers the whole
	// response in memory with no limit, so without this a hostile or broken
	// server could stream until the process runs out of memory. It is well
	// above what any mainstream provider accepts (Gmail and Outlook cap
	// messages at 25 and 150 MB before transfer encoding).
	maxMessageSize = 256 << 20
)

// session is one POP3 connection bound to a context.
type session struct {
	*gopop3.Conn
	nc   *netx.Conn
	stop func() bool
}

// close quits, closes the socket and releases ctx. go-pop3 does not close the
// socket when the greeting fails, so the netx.Conn is closed here regardless.
func (s *session) close() {
	if s.Conn != nil {
		_ = s.Quit()
	}
	if s.nc != nil {
		_ = s.nc.Close()
		s.stop()
	}
}

// ctxDialer adapts go-pop3's context-free Dialer interface to a context.
type ctxDialer struct {
	ctx context.Context
	s   *session
}

func (d *ctxDialer) Dial(network, addr string) (net.Conn, error) {
	nd := net.Dialer{Timeout: 30 * time.Second}
	raw, err := nd.DialContext(d.ctx, network, addr)
	if err != nil {
		return nil, err
	}
	d.s.nc = netx.New(raw, ioTimeout)
	d.s.stop = d.s.nc.Bind(d.ctx)
	return d.s.nc, nil
}

// connect opens a session bound to ctx. Always call close on the result, even
// when err is non-nil.
func (f *Receiver) connect(ctx context.Context) (*session, error) {
	s := &session{}
	opt := f.opt()
	opt.Dialer = &ctxDialer{ctx: ctx, s: s}
	conn, err := gopop3.New(opt).NewConn()
	if err != nil {
		return s, netx.ContextError(ctx, fmt.Errorf("pop3 dial: %w", err))
	}
	s.Conn = conn
	return s, nil
}

// Ping checks the connection to the POP3 server.
func (f *Receiver) Ping(ctx context.Context) error {
	return gsmail.Retry(ctx, f.GetRetryConfig(), func() error {
		conn, err := f.connect(ctx)
		defer conn.close()
		if err != nil {
			return err
		}

		if err := conn.Noop(); err != nil {
			return netx.ContextError(ctx, fmt.Errorf("pop3 noop: %w", err))
		}

		return nil
	})
}

// Search is not supported by POP3.
func (f *Receiver) Search(ctx context.Context, options gsmail.SearchOptions, limit int) ([]gsmail.Email, error) {
	return nil, fmt.Errorf("search not supported by POP3")
}

// Idle is not supported by POP3.
func (f *Receiver) Idle(ctx context.Context) (<-chan gsmail.Email, <-chan error) {
	emailChan := make(chan gsmail.Email)
	errChan := make(chan error, 1)
	close(emailChan)
	errChan <- fmt.Errorf("idle not supported by POP3")
	close(errChan)
	return emailChan, errChan
}

// Receive retrieves the newest messages, most recent first.
// limit must be greater than zero; see gsmail.ErrInvalidLimit.
func (f *Receiver) Receive(ctx context.Context, limit int) ([]gsmail.Email, error) {
	if err := gsmail.CheckLimit(limit); err != nil {
		return nil, err
	}

	var emails []gsmail.Email
	err := gsmail.Retry(ctx, f.GetRetryConfig(), func() error {
		var err error
		emails, err = f.receive(ctx, limit)
		return err
	})
	return emails, err
}

func (f *Receiver) receive(ctx context.Context, limit int) (emails []gsmail.Email, err error) {
	oauth := f.AuthMethod == gsmail.AuthXOAUTH2 || f.AuthMethod == gsmail.AuthOAUTHBEARER
	// This client has no STLS, so without SSL the password would go out in
	// clear text. That is known before dialling.
	if !oauth && !f.SSL && !f.AllowInsecureAuth && !netx.IsLocalhost(f.Host) {
		return nil, gsmail.NonRetryable(fmt.Errorf("pop3 auth: %w; enable SSL, or set AllowInsecureAuth for a trusted server", gsmail.ErrInsecureAuth))
	}

	conn, err := f.connect(ctx)
	defer conn.close()
	if err != nil {
		return nil, err
	}
	defer func() { err = netx.ContextError(ctx, err) }()

	// Authenticate
	if oauth {
		if !f.SSL && !f.AllowInsecureAuth {
			return nil, fmt.Errorf("pop3 oauth2 requires TLS; enable SSL or AllowInsecureAuth for testing")
		}
		if f.TokenSource == nil {
			return nil, fmt.Errorf("pop3 oauth2 token source is nil")
		}
		tok, err := f.TokenSource(ctx)
		if err != nil {
			return nil, fmt.Errorf("pop3 token source: %w", err)
		}

		var authClient sasl.Client
		if f.AuthMethod == gsmail.AuthXOAUTH2 {
			authClient = gsmail.NewXOAUTH2Client(f.Username, tok)
		} else {
			authClient = sasl.NewOAuthBearerClient(&sasl.OAuthBearerOptions{Username: f.Username, Token: tok})
		}

		mech, ir, err := authClient.Start()
		if err != nil {
			return nil, fmt.Errorf("sasl start: %w", err)
		}

		ir64 := base64.StdEncoding.EncodeToString(ir)
		// POP3 AUTH mechanism [initial-response]
		// Use false for isMulti as AUTH mechanism is not expected to return multiline response
		_, err = conn.Cmd("AUTH", false, mech, ir64)
		if err != nil {
			return nil, fmt.Errorf("pop3 authenticate: %w", err)
		}
	} else {
		if err := conn.Auth(f.Username, f.Password); err != nil {
			return nil, fmt.Errorf("pop3 auth: %w", err)
		}
	}

	count, _, err := conn.Stat()
	if err != nil {
		return nil, fmt.Errorf("pop3 stat: %w", err)
	}

	if count == 0 {
		return nil, nil
	}

	start := count
	end := count - limit + 1
	if end < 1 {
		end = 1
	}

	emails = make([]gsmail.Email, 0, start-end+1)
	var retrieved []int

	for i := start; i >= end; i-- {
		// Check context cancellation
		select {
		case <-ctx.Done():
			return emails, ctx.Err()
		default:
		}

		// RetrRaw returns a *bytes.Buffer.
		// POP3 connections are sequential and not thread-safe.
		conn.nc.SetReadLimit(maxMessageSize)
		buf, err := conn.RetrRaw(i)
		conn.nc.SetReadLimit(-1)
		if errors.Is(err, netx.ErrReadLimit) {
			// The same message would blow the same limit on every retry.
			return emails, gsmail.NonRetryable(fmt.Errorf("pop3 retr %d: message larger than %d bytes: %w", i, maxMessageSize, err))
		}
		if err != nil {
			return emails, fmt.Errorf("pop3 retr %d: %w", i, err)
		}

		email, err := gsmail.ParseRawEmail(buf.Bytes())
		if err != nil {
			// Leave an unparseable message on the server rather than deleting
			// mail nobody has managed to read.
			continue
		}
		emails = append(emails, email)
		retrieved = append(retrieved, i)
	}

	// Delete only what was retrieved and parsed, and only once the whole batch
	// has succeeded. The server commits these on QUIT.
	if f.DeleteAfterRetrieve && len(retrieved) > 0 {
		if err := conn.Dele(retrieved...); err != nil {
			return emails, fmt.Errorf("pop3 dele: %w", err)
		}
	}

	return emails, nil
}
