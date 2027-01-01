package gsmail

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"
)

// Reply is what a mail service answered to one send: an HTTP API's status and
// body, or an SMTP server's reply code and text.
type Reply struct {
	// Provider names the transport that answered, e.g. "sendgrid" or "smtp".
	Provider string
	// StatusCode is the HTTP status, or the SMTP reply code.
	StatusCode int
	// Body is the start of the HTTP body, or the SMTP reply text. It can be
	// empty: SendGrid accepts a message with an empty body.
	Body string
	// MessageID is the service's own id for the message it accepted, which its
	// webhooks name it by. Empty when it gave none, and always for SMTP.
	MessageID string
}

type replyKey struct{}

// WithReply returns a context that makes a Send record the service's last
// answer in r, whether the send succeeded or failed. r is left as it was when
// no answer came, such as a connection that was refused.
//
// r is written during Send and must not be read until Send returns, nor shared
// by sends running at the same time.
func WithReply(ctx context.Context, r *Reply) context.Context {
	return context.WithValue(ctx, replyKey{}, r)
}

// RecordReply stores an answer for the caller that asked for it with
// WithReply, and does nothing when nobody did. Senders call it.
func RecordReply(ctx context.Context, r Reply) {
	if dst, _ := ctx.Value(replyKey{}).(*Reply); dst != nil {
		r.Body = strings.ToValidUTF8(r.Body, "")
		*dst = r
	}
}

// RecordHTTPReply records a successful HTTP response. It reads the start of
// the body only when somebody asked for it, and closes nothing.
func RecordHTTPReply(ctx context.Context, provider string, resp *http.Response) {
	if dst, _ := ctx.Value(replyKey{}).(*Reply); dst == nil {
		return
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyLen+utf8.UTFMax))
	if len(body) > maxErrorBodyLen {
		body = append(body[:maxErrorBodyLen], "..."...)
	}
	RecordReply(ctx, Reply{
		Provider: provider, StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(body)),
		MessageID: messageID(resp.Header, body),
	})
}

// messageID finds the id the service gave the message: SendGrid's header, or
// Postmark's and Mailgun's JSON body.
func messageID(h http.Header, body []byte) string {
	if id := h.Get("X-Message-Id"); id != "" {
		return id
	}
	var v struct {
		MessageID string `json:"MessageID"`
		ID        string `json:"id"`
	}
	if json.Unmarshal(body, &v) != nil {
		return ""
	}
	return strings.Trim(cmp.Or(v.MessageID, v.ID), "<>")
}
