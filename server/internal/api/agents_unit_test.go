package api

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSplitAnswer(t *testing.T) {
	if got := splitAnswer("  \n"); len(got) != 0 {
		t.Errorf("empty: %q", got)
	}
	line := strings.Repeat("é", 99) + "\n"
	got := splitAnswer(strings.Repeat(line, 60))
	if len(got) != 2 || strings.ReplaceAll(strings.Join(got, "\n")+"\n", line, "") != "" {
		t.Errorf("split %d parts, not at line ends", len(got))
	}
	got = splitAnswer(strings.Repeat("x", 100_000))
	if len(got) != maxAgentAnswer || !strings.HasSuffix(got[len(got)-1], "too long to post.)") {
		t.Errorf("long: %d parts", len(got))
	}
	for _, p := range got {
		if utf8.RuneCountInString(p) > 4000 {
			t.Error("part over the message limit")
		}
	}
}

func TestSealedKeyBelongsToItsBot(t *testing.T) {
	a := &API{secret: []byte("s")}
	sealed := a.sealKey(1, "sk-key")
	if k, err := a.openKey(1, sealed); err != nil || k != "sk-key" || strings.Contains(string(sealed), "sk-key") {
		t.Error(k, err)
	}
	if _, err := a.openKey(2, sealed); err == nil {
		t.Error("opened for another bot")
	}
	if _, err := (&API{secret: []byte("other")}).openKey(1, sealed); err == nil {
		t.Error("opened with another secret")
	}
}
