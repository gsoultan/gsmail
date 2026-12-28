package pop3

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/gsoultan/gsmail"
)

// The refusal comes before dialling, so the server must see no connection.
// 127.0.0.2 is not one of the exempt localhost names.
func TestPasswordRefusedWithoutTLS(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.2:0")
	if err != nil {
		t.Skipf("no 127.0.0.2 on this system: %v", err)
	}
	defer ln.Close()
	dialled := make(chan struct{}, 8)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			dialled <- struct{}{}
			_ = c.Close()
		}
	}()

	r := NewReceiver("127.0.0.2", ln.Addr().(*net.TCPAddr).Port, "u", "s3cret", false)
	r.SetRetryConfig(gsmail.RetryConfig{MaxRetries: 3, InitialInterval: time.Minute})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err = r.Receive(ctx, 1)
	if !errors.Is(err, gsmail.ErrInsecureAuth) {
		t.Errorf("Receive error = %v, want ErrInsecureAuth", err)
	}
	if gsmail.IsRetryable(err) {
		t.Error("the refusal is retryable")
	}
	if len(dialled) != 0 {
		t.Error("the server was dialled")
	}

	r.AllowInsecureAuth = true
	r.SetRetryConfig(gsmail.RetryConfig{})
	if _, err := r.Receive(ctx, 1); err == nil || errors.Is(err, gsmail.ErrInsecureAuth) {
		t.Errorf("with AllowInsecureAuth: error = %v, want a connection error", err)
	}
	select {
	case <-dialled:
	case <-time.After(2 * time.Second):
		t.Error("with AllowInsecureAuth: the server was not dialled")
	}
}
