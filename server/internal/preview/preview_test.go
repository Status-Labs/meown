package preview

import "testing"

func TestFirstLink(t *testing.T) {
	for body, want := range map[string]string{
		"look https://a.example/x?y=1&z=2, nice":        "https://a.example/x?y=1&z=2",
		"(see http://a.example/x).":                     "http://a.example/x",
		"https://en.wikipedia.org/wiki/Go_(game) yes":   "https://en.wikipedia.org/wiki/Go_(game)",
		"no links, ftp://a.example or https:// or http": "",
		"https://user:pass@a.example/":                  "",
	} {
		if got := FirstLink(body); got != want {
			t.Errorf("%q: got %q, want %q", body, got, want)
		}
	}
}
