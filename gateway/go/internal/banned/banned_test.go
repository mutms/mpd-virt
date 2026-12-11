package banned

import (
	"bufio"
	"strings"
	"testing"
)

func TestMatch(t *testing.T) {
	l, err := parse(bufio.NewScanner(strings.NewReader(`
# comment
telegram.org
t.me  # trailing
Webhook.Site.
149.154.160.0/20
1.2.3.4
`)))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"telegram.org":          "telegram.org",
		"api.telegram.org":      "telegram.org",
		"API.Telegram.ORG.":     "telegram.org",
		"t.me":                  "t.me",
		"x.webhook.site":        "webhook.site",
		"nottelegram.org":       "",
		"telegram.org.evil.com": "",
		"me":                    "",
		"github.com":            "",
		"149.154.160.0/20":      "",
		"1.2.3.4":               "",
		"":                      "",
	} {
		if got := l.Match(name); got != want {
			t.Errorf("Match(%q) = %q, want %q", name, got, want)
		}
	}
	var nilList *List
	if nilList.Match("t.me") != "" {
		t.Error("nil list matched")
	}
}
