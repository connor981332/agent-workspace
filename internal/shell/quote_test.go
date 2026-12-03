package shell

import "testing"

func TestQuote(t *testing.T) {
	cases := map[string]string{
		"/plain/path": "/plain/path",
		"":            "''",
		"with space":  "'with space'",
		"it's":        `'it'\''s'`,
		"$HOME":       "'$HOME'",
		"K=V":         "'K=V'",
		"~/x":         "'~/x'",
		"a;rm -rf /":  "'a;rm -rf /'",
		"glob*":       "'glob*'",
	}
	for in, want := range cases {
		if got := Quote(in); got != want {
			t.Errorf("Quote(%q) = %s, want %s", in, got, want)
		}
	}
}
