package dnsnames

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sample = `Dec 11 10:34:24 dnsmasq[3441]: started, version 2.91 cachesize 150
Dec 11 10:34:25 dnsmasq[3441]: 1 10.162.0.101/36717 query[A] api.github.com from 10.162.0.101
Dec 11 10:34:25 dnsmasq[3441]: 1 10.162.0.101/36717 forwarded api.github.com to 10.160.0.1
Dec 11 10:34:25 dnsmasq[3441]: 1 10.162.0.101/36717 reply api.github.com is 140.82.121.6
Dec 11 10:34:25 dnsmasq[3441]: 2 10.162.0.150/34991 query[A] www.example.com from 10.162.0.150
Dec 11 10:34:25 dnsmasq[3441]: 2 10.162.0.150/34991 reply www.example.com is <CNAME>
Dec 11 10:34:25 dnsmasq[3441]: 2 10.162.0.150/34991 reply example.cdn.net is 104.20.23.154
Dec 11 10:34:25 dnsmasq[3441]: 3 10.160.0.1/43152 query[A] 141.mpd.test from 10.160.0.1
Dec 11 10:34:25 dnsmasq[3441]: 3 10.160.0.1/43152 reply 141.mpd.test is 10.163.141.1
Dec 11 10:34:25 dnsmasq[3441]: 4 10.162.0.101/54771 query[A] nonexist.invalid from 10.162.0.101
Dec 11 10:34:25 dnsmasq[3441]: 4 10.162.0.101/54771 reply nonexist.invalid is NXDOMAIN
Dec 11 10:34:25 dnsmasq[3441]: 5 10.162.0.101/54772 query[A] evil from 10.162.0.101
Dec 11 10:34:25 dnsmasq[3441]: 5 10.162.0.101/54772 reply bad\x1b[31mname is 1.2.3.4
Dec 11 10:34:25 dnsmasq[3441]: 6 10.162.0.101/54773 cached example.com is 172.66.147.243`

func TestAdd(t *testing.T) {
	m := New("")
	for _, l := range strings.Split(sample, "\n") {
		m.Add(l)
	}
	for _, tc := range []struct {
		id, ip, want string
	}{
		{"101", "140.82.121.6", "api.github.com"},
		{"150", "104.20.23.154", "www.example.com"}, // the name asked, not the CNAME target
		{"101", "104.20.23.154", ""},                // another VM's answer
		{"101", "172.66.147.243", "example.com"},    // cached, no query line seen
		{"101", "1.2.3.4", ""},                      // invalid name
		{"141", "10.163.141.1", ""},                 // the Mac's query
	} {
		if got := m.Lookup(tc.id, netip.MustParseAddr(tc.ip)); got != tc.want {
			t.Errorf("Lookup(%s, %s) = %q, want %q", tc.id, tc.ip, got, tc.want)
		}
	}
}

func TestFollow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dnsmasq.log")
	lines := strings.Split(sample, "\n")
	if err := os.WriteFile(path, []byte(strings.Join(lines[:3], "\n")+"\n"+lines[3][:20]), 0o600); err != nil {
		t.Fatal(err)
	}
	m := New(path)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Follow(ctx)
	time.Sleep(700 * time.Millisecond)
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(lines[3][20:] + "\n")
	f.Close()
	ip := netip.MustParseAddr("140.82.121.6")
	for i := 0; i < 30 && m.Lookup("101", ip) == ""; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if got := m.Lookup("101", ip); got != "api.github.com" {
		t.Errorf("a line split across reads: got %q", got)
	}
}

// A connection right after the answer: the lookup reads the log itself
// rather than wait for the next poll.
func TestLookupCatchesUp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dnsmasq.log")
	lines := strings.Split(sample, "\n")
	if err := os.WriteFile(path, []byte(strings.Join(lines[1:4], "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := New(path) // not following
	if got := m.Lookup("101", netip.MustParseAddr("140.82.121.6")); got != "api.github.com" {
		t.Errorf("got %q", got)
	}
}

func TestOnQuery(t *testing.T) {
	m := New("")
	var got []string
	m.OnQuery = func(id, name string) { got = append(got, id+" "+name) }
	m.Add("Dec 11 10:34:25 dnsmasq[12]: 2 10.162.0.141/34991 query[A] API.Telegram.org from 10.162.0.141")
	m.Add("Dec 11 10:34:25 dnsmasq[12]: 2 10.162.0.141/34991 config api.telegram.org is NXDOMAIN")
	m.Add("Dec 11 10:34:25 dnsmasq[12]: 3 10.160.0.1/5353 query[A] t.me from 10.160.0.1")
	m.Add("Dec 11 10:34:25 dnsmasq[12]: 4 10.163.141.7/5353 query[AAAA] t.me from 10.163.141.7")
	want := []string{"141 api.telegram.org", "141 t.me"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("OnQuery got %q, want %q", got, want)
	}
}
