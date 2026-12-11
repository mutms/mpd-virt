package vmstate

import (
	"reflect"
	"testing"
)

// Samples from nft 1.1.3, the version in the gw image.
const (
	hitsJSON  = `{"nftables": [{"metainfo": {"version": "1.1.3"}}, {"set": {"family": "inet", "name": "hits", "table": "gw", "type": ["ipv4_addr", "inet_proto", "inet_service"], "flags": ["timeout", "dynamic"], "timeout": 300, "elem": [{"elem": {"val": {"concat": ["10.162.0.141", "tcp", 22]}, "expires": 299}}]}}]}`
	otherJSON = `{"nftables": [{"metainfo": {}}, {"set": {"name": "hits_other", "elem": [{"elem": {"val": {"concat": ["10.163.141.5", "icmp"]}, "expires": 299}}]}}]}`
	srcJSON   = `{"nftables": [{"metainfo": {}}, {"set": {"name": "locked_src", "type": "ipv4_addr", "elem": ["10.162.0.141", "10.163.150.2"]}}]}`
	emptyJSON = `{"nftables": [{"metainfo": {}}, {"set": {"name": "hits"}}]}`
)

func TestParseElements(t *testing.T) {
	for in, want := range map[string][][]string{
		hitsJSON:  {{"10.162.0.141", "tcp", "22"}},
		otherJSON: {{"10.163.141.5", "icmp"}},
		srcJSON:   {{"10.162.0.141"}, {"10.163.150.2"}},
		emptyJSON: nil,
	} {
		got, err := parseElements([]byte(in))
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("parseElements = %v, %v; want %v", got, err, want)
		}
	}
	if _, err := parseElements([]byte("not json")); err == nil {
		t.Error("bad JSON accepted")
	}
}

func TestElemID(t *testing.T) {
	if id, ok := ElemID([]string{"10.163.141.5", "icmp"}); !ok || id != "141" {
		t.Errorf("ElemID = %q %v", id, ok)
	}
	if _, ok := ElemID([]string{"10.161.0.5"}); ok {
		t.Error("mpdnet address mapped to a VM")
	}
}

func TestSyncScript(t *testing.T) {
	if got := syncScript(Locked, nil); got != "flush set inet gw locked\n" {
		t.Errorf("empty: %q", got)
	}
	want := "flush set inet gw proxied\nadd element inet gw proxied { 10.162.0.141/32, 10.163.141.0/24, 10.162.0.150/32, 10.163.150.0/24 }\n"
	if got := syncScript(Proxied, []string{"141", "150"}); got != want {
		t.Errorf("got %q", got)
	}
}
