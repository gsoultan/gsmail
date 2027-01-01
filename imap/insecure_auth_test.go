package imap

import (
	"bufio"
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/gsoultan/gsmail"
)

// plainServer is an IMAP server without TLS. It answers CAPABILITY with
// capability ("%tag" is replaced) and reports each LOGIN line it receives. It
// listens on 127.0.0.2, which is not one of the exempt localhost names.
func plainServer(t *testing.T, capability string) (string, int, <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.2:0")
	if err != nil {
		t.Skipf("no 127.0.0.2 on this system: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	logins := make(chan string, 8)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = c.Write([]byte("* OK hi\r\n"))
				br := bufio.NewReader(c)
				for {
					line, err := br.ReadString('\n')
					if err != nil {
						return
					}
					f := strings.Fields(line)
					if len(f) < 2 {
						return
					}
					switch strings.ToUpper(f[1]) {
					case "CAPABILITY":
						_, _ = c.Write([]byte(strings.ReplaceAll(capability, "%tag", f[0])))
					case "LOGIN":
						logins <- line
						_, _ = c.Write([]byte(f[0] + " NO denied\r\n"))
					default:
						_, _ = c.Write([]byte(f[0] + " OK done\r\n"))
					}
				}
			}()
		}
	}()
	return "127.0.0.2", ln.Addr().(*net.TCPAddr).Port, logins
}

func TestPasswordRefusedWithoutTLS(t *testing.T) {
	cases := map[string]string{
		"STARTTLS not offered": "* CAPABILITY IMAP4rev1\r\n%tag OK done\r\n",
		"CAPABILITY fails":     "%tag BAD no\r\n",
	}
	for name, capability := range cases {
		t.Run(name, func(t *testing.T) {
			host, port, logins := plainServer(t, capability)
			r := NewReceiver(host, port, "u", "s3cret", false)
			r.SetRetryConfig(gsmail.RetryConfig{MaxRetries: 3, InitialInterval: time.Minute})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			_, err := r.Receive(ctx, 1)
			if !errors.Is(err, gsmail.ErrInsecureAuth) {
				t.Errorf("Receive error = %v, want ErrInsecureAuth", err)
			}
			if gsmail.IsRetryable(err) {
				t.Error("the refusal is retryable")
			}
			select {
			case l := <-logins:
				t.Errorf("the password was sent in clear text: %q", l)
			default:
			}

			// The explicit opt-out still logs in.
			r.AllowInsecureAuth = true
			r.SetRetryConfig(gsmail.RetryConfig{})
			if _, err := r.Receive(ctx, 1); err == nil || errors.Is(err, gsmail.ErrInsecureAuth) {
				t.Errorf("with AllowInsecureAuth: error = %v, want the server's denial", err)
			}
			select {
			case <-logins:
			default:
				t.Error("with AllowInsecureAuth: no LOGIN was sent")
			}
		})
	}
}
