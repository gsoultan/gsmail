package imap

import (
	"bufio"
	"context"
	"crypto/tls"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gsoultan/gsmail"
)

// starttlsServer advertises STARTTLS. mode "badcert" answers OK and then
// presents a certificate the client does not trust; mode "silent" never
// answers STARTTLS. closed
// receives once the client side of the connection is closed.
func starttlsServer(t *testing.T, mode string) (string, int, <-chan struct{}) {
	t.Helper()
	hs := httptest.NewTLSServer(nil)
	cert := hs.TLS.Certificates[0]
	hs.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{}, 4)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = c.Write([]byte("* OK [CAPABILITY IMAP4rev1 STARTTLS] hi\r\n"))
				br := bufio.NewReader(c)
				for {
					line, err := br.ReadString('\n')
					if err != nil {
						closed <- struct{}{}
						return
					}
					f := strings.Fields(line)
					if len(f) >= 2 && strings.EqualFold(f[1], "STARTTLS") {
						if mode == "badcert" {
							_, _ = c.Write([]byte(f[0] + " OK begin\r\n"))
							tc := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{cert}})
							_ = tc.Handshake() // client rejects the untrusted cert
							buf := make([]byte, 1)
							_, err := c.Read(buf)
							for err == nil {
								_, err = c.Read(buf)
							}
							closed <- struct{}{}
							return
						}
						continue // mode "silent": never answer
					}
					if len(f) >= 2 && strings.EqualFold(f[1], "CAPABILITY") {
						_, _ = c.Write([]byte("* CAPABILITY IMAP4rev1 STARTTLS\r\n" + f[0] + " OK\r\n"))
					}
				}
			}()
		}
	}()
	return "127.0.0.1", ln.Addr().(*net.TCPAddr).Port, closed
}

func testStartTLSFailureClosesSocket(t *testing.T, mode string, timeout time.Duration) {
	host, port, closed := starttlsServer(t, mode)
	r := NewReceiver(host, port, "u", "p", false)
	r.SetRetryConfig(gsmail.RetryConfig{})
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := r.Receive(ctx, 1); done <- err }()
	select {
	case err := <-done:
		t.Logf("Receive err: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("Receive did not return")
	}
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("socket left open after STARTTLS failure")
	}
}

// An untrusted certificate is the common case: STARTTLS fails at once and
// nothing but the caller's ctx is left to close the socket.
func TestStartTLSBadCertClosesSocket(t *testing.T) {
	testStartTLSFailureClosesSocket(t, "badcert", 30*time.Second)
}

func TestStartTLSContextExpiryClosesSocket(t *testing.T) {
	testStartTLSFailureClosesSocket(t, "silent", 200*time.Millisecond)
}
