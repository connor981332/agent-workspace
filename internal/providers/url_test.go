package providers

import (
	"strings"
	"testing"

	"github.com/connor981332/agent-workspace/internal/config"
)

// TestUnusableURLIsNotShown: a URL aw cannot parse cannot be redacted either, so the error leaves
// all of it out, wherever in it the password sits.
func TestUnusableURLIsNotShown(t *testing.T) {
	constructors := map[string]func(string) error{
		"postgres": func(u string) error { _, err := newPostgres(&config.Data{URL: u}, "shop"); return err },
		"redis":    func(u string) error { _, err := newRedis(&config.Data{URL: u}); return err },
	}
	for scheme, open := range constructors {
		for name, rest := range map[string]string{
			"malformed escape":    "://synthetic-user:synthetic-%zz-pass@db.invalid:5432",
			"password with slash": "://synthetic-user:synthetic/pass@db.invalid:5432",
			"malformed port":      "://synthetic-user:synthetic-pass@db.invalid:port",
			"no slashes":          ":synthetic-user:synthetic-pass@db.invalid:5432",
			"no host":             "://synthetic-user:synthetic-pass@:5432",
			"password in query":   ":///shop?password=synthetic-pass",
		} {
			t.Run(scheme+" "+name, func(t *testing.T) {
				err := open(scheme + rest)
				if err == nil {
					t.Fatal("the URL was accepted")
				}
				for _, part := range []string{"synthetic", "pass@", "db.invalid"} {
					if strings.Contains(err.Error(), part) {
						t.Errorf("the error shows %q of the URL: %v", part, err)
					}
				}
				for _, want := range []string{"the " + scheme + " url", "[lanes.data]", "→ write " + scheme + "://"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the error does not say %q: %v", want, err)
					}
				}
			})
		}
		if err := open(scheme + "://synthetic-user:synthetic-pass@db.invalid:5432"); err != nil {
			t.Errorf("a usable %s URL was refused: %v", scheme, err)
		}
	}
}
