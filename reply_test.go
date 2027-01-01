package gsmail_test

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gsoultan/gsmail"
	"github.com/gsoultan/gsmail/mailgun"
	"github.com/gsoultan/gsmail/postmark"
	"github.com/gsoultan/gsmail/sendgrid"
	"github.com/gsoultan/gsmail/ses"
	"github.com/gsoultan/gsmail/smtp"
)

var replyEmail = gsmail.Email{From: "a@example.com", To: []string{"b@example.com"}, Subject: "s", Body: []byte("hi")}

// Every HTTP sender hands back the service's answer, accepted or refused,
// and a send nobody asked about works as before.
func TestWithReplyHTTP(t *testing.T) {
	senders := map[string]func(url string) gsmail.Sender{
		"sendgrid": func(u string) gsmail.Sender { s := sendgrid.NewSender("k"); s.BaseURL = u; return s },
		"postmark": func(u string) gsmail.Sender { s := postmark.NewSender("k"); s.BaseURL = u; return s },
		"mailgun":  func(u string) gsmail.Sender { s := mailgun.NewSender("example.com", "k"); s.BaseURL = u; return s },
		"ses":      func(u string) gsmail.Sender { return ses.NewSender("us-east-1", "id", "secret", u) },
	}
	for name, build := range senders {
		t.Run(name, func(t *testing.T) {
			status, body := 200, `{"MessageId":"m-1"}`
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if status >= 400 {
					w.Header().Set("X-Amzn-ErrorType", "MessageRejected")
				}
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
			}))
			defer srv.Close()
			s := build(srv.URL)
			s.SetRetryConfig(gsmail.RetryConfig{})

			if err := s.Send(t.Context(), replyEmail); err != nil {
				t.Fatal(err)
			}
			var r gsmail.Reply
			if err := s.Send(gsmail.WithReply(t.Context(), &r), replyEmail); err != nil {
				t.Fatal(err)
			}
			if r != (gsmail.Reply{Provider: name, StatusCode: 200, Body: body, MessageID: "m-1"}) {
				t.Errorf("accepted: %+v", r)
			}

			status, body = 400, `{"message":"bad sender"}`
			r = gsmail.Reply{}
			if err := s.Send(gsmail.WithReply(t.Context(), &r), replyEmail); err == nil {
				t.Fatal("a 400 was taken as sent")
			}
			if r.Provider != name || r.StatusCode != 400 || !strings.Contains(r.Body, "bad sender") {
				t.Errorf("refused: %+v", r)
			}

			srv.Close()
			r = gsmail.Reply{}
			if err := s.Send(gsmail.WithReply(t.Context(), &r), replyEmail); err == nil || r != (gsmail.Reply{}) {
				t.Errorf("no answer: err %v, reply %+v", err, r)
			}
		})
	}
}

// The SMTP server's final reply, which carries its queue id, reaches the
// caller, pooled or not; so does a refusal.
func TestWithReplySMTP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				say := func(s string) { _, _ = c.Write([]byte(s + "\r\n")) }
				say("220 test")
				data := false
				for sc := bufio.NewScanner(c); sc.Scan(); {
					line := strings.ToUpper(strings.TrimSuffix(sc.Text(), "\r"))
					switch {
					case data:
						if line == "." {
							data = false
							say("250 2.0.0 OK queued as ABC123")
						}
					case line == "DATA":
						data = true
						say("354 go")
					case strings.Contains(line, "REFUSED@"):
						say("550 5.1.1 no such user")
					case line == "QUIT":
						say("221 bye")
						return
					default:
						say("250 ok")
					}
				}
			}()
		}
	}()
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	n, _ := strconv.Atoi(port)
	for _, pooled := range []bool{false, true} {
		s := smtp.NewSender(host, n, "", "", false)
		if pooled {
			s.EnablePool(smtp.PoolConfig{MaxIdle: 1, MaxOpen: 1})
		}
		for range 2 { // the second pooled send reuses the connection
			var r gsmail.Reply
			if err := s.Send(gsmail.WithReply(context.Background(), &r), replyEmail); err != nil {
				t.Fatal(err)
			}
			if r != (gsmail.Reply{Provider: "smtp", StatusCode: 250, Body: "2.0.0 OK queued as ABC123"}) {
				t.Errorf("pooled %v: %+v", pooled, r)
			}
		}
		bad := replyEmail
		bad.To = []string{"refused@example.com"}
		var r gsmail.Reply
		if err := s.Send(gsmail.WithReply(context.Background(), &r), bad); err == nil || r.StatusCode != 550 || !strings.Contains(r.Body, "no such user") {
			t.Errorf("pooled %v refused: err %v, %+v", pooled, err, r)
		}
		_ = s.Close()
	}
}

// SendGrid names the message in a header, Mailgun in angle brackets.
func TestReplyMessageID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "mail/send") {
			w.Header().Set("X-Message-Id", "sg-1")
			w.WriteHeader(http.StatusAccepted)
			return
		}
		_, _ = w.Write([]byte(`{"id":"<mg-1@example.com>","message":"Queued. Thank you."}`))
	}))
	defer srv.Close()
	sg := sendgrid.NewSender("k")
	sg.BaseURL = srv.URL
	mg := mailgun.NewSender("example.com", "k")
	mg.BaseURL = srv.URL
	for want, s := range map[string]gsmail.Sender{"sg-1": sg, "mg-1@example.com": mg} {
		var r gsmail.Reply
		if err := s.Send(gsmail.WithReply(t.Context(), &r), replyEmail); err != nil {
			t.Fatal(err)
		}
		if r.MessageID != want {
			t.Errorf("MessageID = %q, want %q", r.MessageID, want)
		}
	}
}
