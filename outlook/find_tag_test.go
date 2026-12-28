package outlook

import (
	"bytes"
	"testing"
)

const wrapperTable = `<table role="presentation" width="100%" cellspacing="0" cellpadding="0" border="0"><tr><td>`

// convertShort converts in and shortens the injected head block to {TAGS}.
func convertShort(in string) string {
	return string(bytes.ReplaceAll(ToOutlookHTML([]byte(in)), outlookHeadTags, []byte("{TAGS}")))
}

// <header> starts with the same bytes as <head>. It used to be taken for it,
// so the <meta> and <style> block landed inside the visible <header>.
func TestToOutlookHTML_HeaderIsNotHead(t *testing.T) {
	ns := vmlNamespacesForTest()
	cases := map[string]struct{ in, want string }{
		"fragment": {
			`<header>Hi</header><p>x</p>`,
			`<!DOCTYPE html><html lang="en"><head>{TAGS}</head><body id="OutlookHolder">` + wrapperTable +
				`<header>Hi</header><p>x</p></td></tr></table></body></html>`,
		},
		"document without head": {
			`<html><body><header>Hi</header></body></html>`,
			`<html` + ns + ` lang="en">` + "\n<head>{TAGS}</head><body>" + wrapperTable +
				`<header>Hi</header></td></tr></table></body></html>`,
		},
		"document with head": {
			`<html><head></head><body><header>Hi</header></body></html>`,
			`<html` + ns + ` lang="en"><head>{TAGS}</head><body>` + wrapperTable +
				`<header>Hi</header></td></tr></table></body></html>`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := convertShort(tc.in); got != tc.want {
				t.Errorf("ToOutlookHTML(%q)\n got: %s\nwant: %s", tc.in, got, tc.want)
			}
		})
	}
}

// Tag names are case-insensitive in HTML. A mixed-case document used to be
// treated as a fragment and nested inside a second <html>.
func TestToOutlookHTML_MixedCaseTags(t *testing.T) {
	in := `<Html><Head></Head><Body>x</Body></Html>`
	want := `<Html` + vmlNamespacesForTest() + ` lang="en"><Head>{TAGS}</Head><Body>` + wrapperTable +
		`x</td></tr></table></Body></Html>`
	if got := convertShort(in); got != want {
		t.Errorf("ToOutlookHTML(%q)\n got: %s\nwant: %s", in, got, want)
	}
}

func TestFindTag(t *testing.T) {
	cases := []struct {
		html string
		want int
	}{
		{"", -1},
		{"<", -1},
		{"<head", -1}, // never closed
		{"<header>", -1},
		{"<head>", 0},
		{"a<HEAD/>", 1},
		{"<header><head\n>", 8},
		{"<<head >", 1},
	}
	for _, tc := range cases {
		if got := findTag([]byte(tc.html), tagHead); got != tc.want {
			t.Errorf("findTag(%q) = %d, want %d", tc.html, got, tc.want)
		}
	}
}
