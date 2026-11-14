package main

import "testing"

func TestResolveMykidURL(t *testing.T) {
	const base = "https://mykid.no"
	ok := map[string]string{
		"/foreldre":              "https://mykid.no/foreldre",
		"foreldre/x.pdf":         "https://mykid.no/foreldre/x.pdf",
		"https://mykid.no/a?b=c": "https://mykid.no/a?b=c",
		"/../../etc":             "https://mykid.no/etc",
		"@evil.com/x":            "https://mykid.no/@evil.com/x",
	}
	for in, want := range ok {
		got, err := resolveMykidURL(base, in)
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"//evil.com/x",
		"https://evil.com/x",
		"http://mykid.no/x",
		"https://user@mykid.no/x",
		"https://mykid.no@evil.com/x",
		"https://mykid.no.evil.com/x",
		"https://mykid.no:8443/x",
		"javascript:alert(1)",
	} {
		if got, err := resolveMykidURL(base, in); err == nil {
			t.Errorf("%q: accepted as %q", in, got)
		}
	}
}
