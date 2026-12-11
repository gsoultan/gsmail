package pop3

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/gsoultan/gsmail"
)

// go-pop3 dials without a context and reads the greeting with no deadline.
func TestReceiveHonoursContextWhenGreetingNeverArrives(t *testing.T) {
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
			go func() { defer c.Close(); <-done }()
		}
	}()

	r := NewReceiver("127.0.0.1", ln.Addr().(*net.TCPAddr).Port, "u", "p", false)
	r.SetRetryConfig(gsmail.RetryConfig{})
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	errc := make(chan error, 1)
	go func() { _, err := r.Receive(ctx, 1); errc <- err }()
	select {
	case err := <-errc:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want context.DeadlineExceeded", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Receive ignored its context")
	}
}
