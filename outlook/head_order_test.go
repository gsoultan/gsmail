package outlook

import (
	"bytes"
	"testing"
)

// A <head> that comes before <html> used to make ToOutlookHTML slice
// backwards and panic. Panmail passes user HTML straight through here, so a
// pasted or hand-written email could take down the send.
func TestToOutlookHTML_HeadBeforeHTML(t *testing.T) {
	cases := []string{
		`<head></head><html>`,
		`<head><title>x</title></head><html><body>hi</body></html>`,
		`<HEAD><TITLE>x</TITLE></HEAD><HTML><BODY>hi</BODY></HTML>`,
		`<head><style>p{}</style></head><html lang="de"><body><table><tr><td>a</td></tr></table></body></html>`,
		`<head>`, // no <html> at all
		`<head <html>`,
		`<!DOCTYPE html><head><meta charset="utf-8"></head><html xmlns:v="urn:schemas-microsoft-com:vml"><body>x</body></html>`,
	}
	for _, in := range cases {
		t.Run(in, func(t *testing.T) {
			out := ToOutlookHTML([]byte(in))
			if !bytes.Contains(out, outlookHeadTags) {
				t.Errorf("ToOutlookHTML(%q) lost the Outlook head tags:\n%s", in, out)
			}
			if !AlreadyConverted(out) {
				t.Errorf("ToOutlookHTML(%q) is not recognised as converted:\n%s", in, out)
			}
			// Converting again must neither panic nor grow the document.
			if again := ToOutlookHTML(out); !bytes.Equal(again, out) {
				t.Errorf("second conversion changed the output of %q", in)
			}
		})
	}
}

func TestToOutlookHTML_HeadBeforeHTMLOutput(t *testing.T) {
	in := `<head><title>x</title></head><html><body>hi</body></html>`
	want := `<head><title>x</title></head><html` + vmlNamespacesForTest() + ` lang="en">` +
		"\n<head>" + string(outlookHeadTags) + `</head>` +
		`<body><table role="presentation" width="100%" cellspacing="0" cellpadding="0" border="0"><tr><td>hi</td></tr></table></body></html>`
	if got := string(ToOutlookHTML([]byte(in))); got != want {
		t.Errorf("ToOutlookHTML(%q)\n got: %s\nwant: %s", in, got, want)
	}
}

func vmlNamespacesForTest() string {
	var b []byte
	appendMissingNamespaces(&b, []byte("<html>"))
	return string(b)
}

// ToOutlookHTML takes whatever HTML a user typed, so no input may make it
// panic. The seeds are inputs that crashed it before.
func FuzzToOutlookHTML(f *testing.F) {
	for _, s := range []string{
		`<head></head><html>`,
		`<head><html>`,
		`<HEAD><HTML>`,
		`<head <html>`,
		`</BODY><HEAD</Td><body<body</BODY>/<!--[if gte mso 9]><html<table</head>`,
		`<head<HEAD/><htmlxmlns:o="o"</BODY>/`,
		`<html><head><title>x</title></head><body><table><tr><td></td></tr></table></body></html>`,
		`<p>fragment</p>`,
		`<body><img src="x"/></body>`,
		``,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		out := ToOutlookHTML(in)
		_ = ToOutlookHTML(out)
		_ = IsOutlookCompatible(in)
		_ = AlreadyConverted(in)
	})
}
