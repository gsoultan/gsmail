// Package netx wraps protocol connections so that a silent or hostile server
// cannot hold a caller forever.
//
// net/smtp, go-imap and go-pop3 all take a net.Conn and then do blocking I/O on
// it with no deadline and no context. Without this wrapper, a server that
// accepts the TCP connection and never sends its greeting (or stalls halfway
// through DATA) parks the calling goroutine indefinitely, and cancelling the
// caller's context does nothing.
package netx

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync/atomic"
	"time"
)

// ErrReadLimit is returned by Read once the byte budget set with SetReadLimit
// is spent.
var ErrReadLimit = errors.New("netx: read limit exceeded")

// aLongTimeAgo is a non-zero time in the past: setting it as a deadline makes
// every pending and future I/O call fail immediately.
var aLongTimeAgo = time.Unix(1, 0)

// Conn is a net.Conn with an optional per-operation inactivity timeout, an
// optional read budget, and a one-way switch that fails all further I/O.
type Conn struct {
	net.Conn

	// idle, if positive, is re-armed as the deadline before every Read and
	// Write: it bounds how long the peer may stay silent, not how long the
	// whole conversation takes.
	idle time.Duration

	// limit is the remaining read budget; negative means unlimited. It is
	// only touched by the goroutine doing the reads.
	limit int64

	expired atomic.Bool
}

// New wraps c. idle <= 0 disables the inactivity timeout.
func New(c net.Conn, idle time.Duration) *Conn {
	return &Conn{Conn: c, idle: idle, limit: -1}
}

// Expire makes every pending and future Read and Write fail. It is safe to
// call from any goroutine and is permanent.
func (c *Conn) Expire() {
	c.expired.Store(true)
	_ = c.Conn.SetDeadline(aLongTimeAgo)
}

// Bind expires the connection when ctx is done. Call the returned stop
// function once the connection no longer serves ctx; it reports false if the
// connection was already expired by ctx.
func (c *Conn) Bind(ctx context.Context) (stop func() bool) {
	return context.AfterFunc(ctx, c.Expire)
}

// SetReadLimit bounds how many more bytes Read may return; n < 0 removes the
// bound. It must be called from the goroutine that reads.
func (c *Conn) SetReadLimit(n int64) { c.limit = n }

func (c *Conn) arm(set func(time.Time) error) error {
	if c.expired.Load() {
		return os.ErrDeadlineExceeded
	}
	if c.idle > 0 {
		_ = set(time.Now().Add(c.idle))
		// Expire may have run between the check above and the Set: it stores
		// the flag before moving the deadline, so seeing it unset here means
		// its deadline lands after ours. Seeing it set means ours may have
		// overwritten it, so put it back.
		if c.expired.Load() {
			_ = c.Conn.SetDeadline(aLongTimeAgo)
			return os.ErrDeadlineExceeded
		}
	}
	return nil
}

// Read implements net.Conn.
func (c *Conn) Read(b []byte) (int, error) {
	if c.limit == 0 {
		return 0, ErrReadLimit
	}
	if c.limit > 0 && int64(len(b)) > c.limit {
		b = b[:c.limit]
	}
	if err := c.arm(c.Conn.SetReadDeadline); err != nil {
		return 0, err
	}
	n, err := c.Conn.Read(b)
	if c.limit > 0 {
		c.limit -= int64(n)
	}
	return n, err
}

// Write implements net.Conn.
func (c *Conn) Write(b []byte) (int, error) {
	if err := c.arm(c.Conn.SetWriteDeadline); err != nil {
		return 0, err
	}
	return c.Conn.Write(b)
}

// ContextError attributes err to ctx when ctx is what ended the operation, so
// callers and Retry see context.Canceled or DeadlineExceeded rather than a
// bare i/o timeout.
func ContextError(ctx context.Context, err error) error {
	if err == nil || ctx.Err() == nil || errors.Is(err, ctx.Err()) {
		return err
	}
	return fmt.Errorf("%w: %w", context.Cause(ctx), err)
}

// IsLocalhost reports whether host names the loopback interface, where an
// unencrypted authentication cannot be intercepted from the network. This
// mirrors the exemption net/smtp.PlainAuth makes.
func IsLocalhost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}
