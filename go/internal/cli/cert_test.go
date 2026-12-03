package cli

import "testing"

func TestCheckCertName(t *testing.T) {
	for _, ok := range []string{"git.mpd.test", "devoci.mpd.test", "a.b.mpd.test"} {
		if err := checkCertName(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"mpd.test", "101.mpd.test", "x.101.mpd.test", "git.example.com", "Git.mpd.test", "10.1.10.101"} {
		if checkCertName(bad) == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
}
