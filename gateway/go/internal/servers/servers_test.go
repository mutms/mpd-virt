package servers

import "testing"

func TestCheckName(t *testing.T) {
	for _, ok := range []string{"git.mpd.test", "oci.home.mpd.test", "nas-1.mpd.test"} {
		if err := CheckName(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"mpd.test", "git.example.com", "Git.mpd.test", "-x.mpd.test",
		"101.mpd.test", "site.101.mpd.test", "a..mpd.test", "x.mpd.test.", "x y.mpd.test",
	} {
		if CheckName(bad) == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
}

func TestCheckIP(t *testing.T) {
	if CheckIP("10.1.10.101") != nil {
		t.Error("a plain IPv4 address must pass")
	}
	for _, bad := range []string{"", "10.1.10", "fd00::1", "10.1.10.101 x", "host"} {
		if CheckIP(bad) == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
}

func TestRender(t *testing.T) {
	got := render([]Server{{"git.mpd.test", "10.1.10.101"}, {"oci.mpd.test", "10.1.10.5"}})
	if want := "10.1.10.101 git.mpd.test\n10.1.10.5 oci.mpd.test\n"; got != want {
		t.Errorf("render = %q, want %q", got, want)
	}
}
