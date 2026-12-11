package netx

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

func pipe(t *testing.T) (client, server net.Conn) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	acc := make(chan net.Conn, 1)
	go func() { c, _ := ln.Accept(); acc <- c }()
	client, err = net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	server = <-acc
	t.Cleanup(func() { client.Close(); server.Close() })
	return client, server
}

func TestBindUnblocksPendingRead(t *testing.T) {
	c, _ := pipe(t)
	nc := New(c, 0)
	ctx, cancel := context.WithCancel(context.Background())
	defer nc.Bind(ctx)()
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	_, err := nc.Read(make([]byte, 1))
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
	// Expiry is permanent even with an inactivity timeout re-arming.
	nc.idle = time.Hour
	if _, err := nc.Write([]byte("x")); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("write after expiry: err = %v", err)
	}
}

func TestIdleTimeout(t *testing.T) {
	c, _ := pipe(t)
	nc := New(c, 50*time.Millisecond)
	start := time.Now()
	_, err := nc.Read(make([]byte, 1))
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("idle timeout took %s", d)
	}
}

func TestReadLimit(t *testing.T) {
	c, s := pipe(t)
	go func() { _, _ = s.Write(make([]byte, 100)) }()
	nc := New(c, 0)
	nc.SetReadLimit(10)
	b, err := io.ReadAll(nc)
	if !errors.Is(err, ErrReadLimit) || len(b) != 10 {
		t.Fatalf("read %d bytes, err %v; want 10 and ErrReadLimit", len(b), err)
	}
	nc.SetReadLimit(-1)
	if n, err := io.ReadFull(nc, make([]byte, 90)); n != 90 || err != nil {
		t.Fatalf("after lifting limit: n=%d err=%v", n, err)
	}
}

func TestContextError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	base := errors.New("i/o")
	if ContextError(ctx, base) != base {
		t.Fatal("live ctx must not rewrap")
	}
	cancel()
	err := ContextError(ctx, base)
	if !errors.Is(err, context.Canceled) || !errors.Is(err, base) {
		t.Fatalf("err = %v, want both causes", err)
	}
	if ContextError(ctx, nil) != nil {
		t.Fatal("nil must stay nil")
	}
}
