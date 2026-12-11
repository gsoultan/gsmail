package smtp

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

// silentServer accepts connections and runs script on each; it never closes
// them before the test ends, so a client that does not honour its context
// blocks until the test times out.
func silentServer(t *testing.T, script func(net.Conn)) (host string, port int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() { close(done); _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				script(c)
				<-done
			}()
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return "127.0.0.1", addr.Port
}

func noRetry(s *Sender) {
	s.SetRetryConfig(gsmail.RetryConfig{MaxRetries: 0})
}

func sendWithin(t *testing.T, s *Sender, limit time.Duration) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	errc := make(chan error, 1)
	go func() {
		errc <- s.Send(ctx, gsmail.Email{From: "a@example.com", To: []string{"b@example.com"}, Body: []byte("hi")})
	}()
	select {
	case err := <-errc:
		return err
	case <-time.After(limit):
		t.Fatalf("Send ignored its context and was still blocked after %s", limit)
		return nil
	}
}

// A server that accepts TCP and never sends the 220 greeting used to park
// Send forever: smtp.NewClient had no deadline and never looked at ctx.
func TestSendHonoursContextWhenGreetingNeverArrives(t *testing.T) {
	host, port := silentServer(t, func(net.Conn) {})
	s := NewSender(host, port, "", "", false)
	noRetry(s)
	err := sendWithin(t, s, 5*time.Second)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
}

// The same server stalling after DATA: the message body is written and the
// final reply never comes.
func TestSendHonoursContextWhenServerStallsAfterData(t *testing.T) {
	host, port := silentServer(t, func(c net.Conn) {
		r := bufio.NewReader(c)
		_, _ = c.Write([]byte("220 hi\r\n"))
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			switch {
			case strings.HasPrefix(line, "EHLO"):
				_, _ = c.Write([]byte("250 ok\r\n"))
			case strings.HasPrefix(line, "DATA"):
				_, _ = c.Write([]byte("354 go\r\n"))
			case line == ".\r\n":
				return // swallow the end of data and say nothing
			case strings.HasPrefix(line, "MAIL"), strings.HasPrefix(line, "RCPT"):
				_, _ = c.Write([]byte("250 ok\r\n"))
			}
		}
	})
	s := NewSender(host, port, "", "", false)
	noRetry(s)
	err := sendWithin(t, s, 5*time.Second)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
}

func TestPooledSendHonoursContextWhenGreetingNeverArrives(t *testing.T) {
	host, port := silentServer(t, func(net.Conn) {})
	s := NewSender(host, port, "", "", false)
	noRetry(s)
	s.EnablePool(PoolConfig{MaxIdle: 1, MaxOpen: 1})
	defer s.Close()
	err := sendWithin(t, s, 5*time.Second)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if st := s.Pool.Stats(); st.OpenConnections != 0 {
		t.Fatalf("pool still counts %d open connections after a failed dial", st.OpenConnections)
	}
}

func TestPingHonoursContextWhenGreetingNeverArrives(t *testing.T) {
	host, port := silentServer(t, func(net.Conn) {})
	s := NewSender(host, port, "", "", false)
	noRetry(s)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	errc := make(chan error, 1)
	go func() { errc <- s.Ping(ctx) }()
	select {
	case err := <-errc:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want context.DeadlineExceeded", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Ping ignored its context")
	}
}
