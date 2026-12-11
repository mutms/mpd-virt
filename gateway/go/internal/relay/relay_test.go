package relay

import (
	"bufio"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
)

func TestAllowed(t *testing.T) {
	for addr, want := range map[string]bool{
		"93.184.216.34":   true,
		"192.168.1.10":    true, // the LAN is reachable through gw anyway
		"10.160.0.1":      false,
		"10.160.254.2":    false,
		"10.161.0.20":     false,
		"10.162.0.1":      false,
		"10.163.150.2":    false,
		"127.0.0.1":       false,
		"169.254.169.254": false,
		"0.0.0.0":         false,
		"224.0.0.1":       false,
		"255.255.255.255": false,
		"::1":             false,
	} {
		if got := Allowed(netip.MustParseAddr(addr)); got != want {
			t.Errorf("Allowed(%s) = %v, want %v", addr, got, want)
		}
	}
}

// fakeProxy answers one CONNECT with reply, then sends tail.
func fakeProxy(t *testing.T, reply, tail string) (net.Conn, chan string) {
	t.Helper()
	gw, proxy := net.Pipe()
	got := make(chan string, 1)
	go func() {
		br := bufio.NewReader(proxy)
		var head strings.Builder
		for {
			line, err := br.ReadString('\n')
			head.WriteString(line)
			if err != nil || line == "\r\n" {
				break
			}
		}
		got <- head.String()
		io.WriteString(proxy, reply+tail)
		proxy.Close()
	}()
	return gw, got
}

func TestHandshake(t *testing.T) {
	dst := netip.MustParseAddrPort("93.184.216.34:443")
	up, got := fakeProxy(t, "HTTP/1.1 200 Connection established\r\nX: y\r\n\r\n", "early")
	br, err := handshake(up, dst, map[string]string{"X-Mpd-VM": "mpd-141", "X-Mpd-Src": "10.162.0.141:40000", "X-Mpd-Name": "example.com"})
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	if h := <-got; h != "CONNECT 93.184.216.34:443 HTTP/1.1\r\nHost: 93.184.216.34:443\r\nX-Mpd-VM: mpd-141\r\nX-Mpd-Src: 10.162.0.141:40000\r\nX-Mpd-Name: example.com\r\n\r\n" {
		t.Errorf("request %q", h)
	}
	if rest, _ := io.ReadAll(br); string(rest) != "early" {
		t.Errorf("bytes past the head lost: %q", rest)
	}

	for _, reply := range []string{
		"HTTP/1.1 403 Forbidden\r\n\r\n",
		"SSH-2.0-x\r\n",
		"HTTP/1.1 200 OK\r\n" + strings.Repeat("X: y\r\n", 2000) + "\r\n",
	} {
		up, _ := fakeProxy(t, reply, "")
		if _, err := handshake(up, dst, nil); err == nil {
			t.Errorf("reply %.30q accepted", reply)
		}
	}
}
