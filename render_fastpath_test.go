package gsmail

import (
	"bytes"
	"encoding/base64"
	"io"
	"testing"
)

// referenceMIMEBase64 is the straightforward definition: standard base64,
// CRLF after every 76 characters except at the very end.
func referenceMIMEBase64(src []byte) []byte {
	enc := base64.StdEncoding.EncodeToString(src)
	var out bytes.Buffer
	for i := 0; i < len(enc); i += 76 {
		if i > 0 {
			out.WriteString("\r\n")
		}
		out.WriteString(enc[i:min(i+76, len(enc))])
	}
	return out.Bytes()
}

// plainWriter hides *bufferWriter so the chunked path is exercised.
type plainWriter struct{ io.Writer }

func TestMIMEBase64MatchesReference(t *testing.T) {
	sizes := []int{0, 1, 2, 3, 56, 57, 58, 113, 114, 115, 57 * 64, 57*64 + 1, 57*64*2 - 1, 57 * 64 * 3, 100000}
	for _, n := range sizes {
		src := make([]byte, n)
		for i := range src {
			src[i] = byte(i*31 + 7)
		}
		want := referenceMIMEBase64(src)

		if got := appendMIMEBase64(nil, src); !bytes.Equal(got, want) {
			t.Fatalf("append n=%d mismatch", n)
		}
		if got := mimeBase64Len(n); got != len(want) {
			t.Fatalf("mimeBase64Len(%d) = %d, want %d", n, got, len(want))
		}

		buf := []byte("prefix")
		if err := writeMIMEBase64(newBufferWriter(&buf), src); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(buf[6:], want) {
			t.Fatalf("buffer path n=%d mismatch", n)
		}

		var out bytes.Buffer
		if err := writeMIMEBase64(plainWriter{&out}, src); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(out.Bytes(), want) {
			t.Fatalf("chunked path n=%d mismatch", n)
		}
	}
}

func TestEstimateMessageSizeCoversRender(t *testing.T) {
	for _, e := range []Email{
		benchEmail(0, 0), benchEmail(4, 1), benchEmail(64, 256),
		{From: "a@example.com", To: []string{"b@example.com"}, Body: []byte("t"), HTMLBody: []byte("<p>h</p>"),
			Attachments: []Attachment{{Filename: "f.bin", Data: make([]byte, 70000)}, {Filename: "g", Data: []byte("x")}}},
	} {
		msg, err := RenderMessage(e)
		if err != nil {
			t.Fatal(err)
		}
		if est := estimateMessageSize(&e); est < len(msg) {
			t.Fatalf("estimate %d < rendered %d", est, len(msg))
		}
	}
}

func TestFormatAddressFastPathMatchesParser(t *testing.T) {
	slow := func(s string) string {
		s = sanitizeHeaderValue(s)
		if a, err := ParseEmailAddress(s); err == nil && a != nil {
			if a.Name == "" {
				return a.Address
			}
			return a.String()
		}
		return s
	}
	for _, s := range []string{
		"a@example.com", "first.last@sub.example.co.uk", "a+tag@example.com",
		"a..b@example.com", ".a@example.com", "a.@example.com", "a@example..com",
		"a@.example.com", "o'neil@example.com", "x{y}|z~@example.com", "a@b",
		"!#$%&'*+-/=?^_`{|}~@example.com", "a@-example.com", "UPPER@EXAMPLE.COM",
	} {
		if !isBareAddress(s) {
			t.Fatalf("%q should take the fast path", s)
		}
		if got, want := FormatAddress(s), slow(s); got != want {
			t.Fatalf("FormatAddress(%q) = %q, parser path gives %q", s, got, want)
		}
	}
	for _, s := range []string{"", "@", "a@", "@b", "a@@b", "a b@c", "<a@b>", "A <a@b>", "a@b\r\n", "é@b", `"q"@b`, "a(c)@b", "a@[1.2.3.4]"} {
		if isBareAddress(s) {
			t.Fatalf("%q must not take the fast path", s)
		}
	}
}

func FuzzFormatAddressFastPath(f *testing.F) {
	f.Add("a@example.com")
	f.Add("a..b@x")
	f.Fuzz(func(t *testing.T, s string) {
		if !isBareAddress(s) {
			return
		}
		a, err := ParseEmailAddress(s)
		if err == nil && a != nil && a.Name == "" && a.Address != s {
			t.Fatalf("parser formats %q as %q", s, a.Address)
		}
		if err == nil && a != nil && a.Name != "" {
			t.Fatalf("parser found a display name in bare %q", s)
		}
	})
}
