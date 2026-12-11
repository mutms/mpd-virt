package mgmt

import (
	"strings"
	"testing"
)

func TestReadRequest(t *testing.T) {
	for in, want := range map[string]string{
		"GET /x?reason=manual%20check HTTP/1.1\r\nHost: 10.160.254.3\r\nUser-Agent: curl\r\n\r\n": "GET 10.160.254.3/x?reason=manual%20check",
		"POST /api HTTP/1.1\r\nhost:  mgmt \r\n\r\n":                                              "POST mgmt/api",
		"GET /no-host HTTP/1.0\r\n\r\n":                                                           "GET /no-host",
		"":                                                                                        "(no request)",
		"SSH-2.0-OpenSSH_10.0\r\n":                                                                "(not http) SSH-2.0-OpenSSH_10.0",
		"GET /partial HTTP/1.1\r\nHost: a":                                                        "GET a/partial",
	} {
		if got := readRequest(strings.NewReader(in)); got != want {
			t.Errorf("readRequest(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDescribe(t *testing.T) {
	for _, tc := range []struct {
		in   []string
		want string
	}{
		{[]string{"10.162.0.141", "tcp", "22"}, "tcp/22"},
		{[]string{"10.162.0.141", "17", "53"}, "udp/53"},
		{[]string{"10.162.0.141", "icmp"}, "icmp"},
		{[]string{"10.162.0.141"}, "?"},
	} {
		if got := describe(tc.in); got != tc.want {
			t.Errorf("describe(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
