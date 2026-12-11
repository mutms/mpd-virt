package gw

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"
)

// The wg0 public key is the one VM-controlled string handed to gw —
// only exactly a key may pass.
func TestCheckKey(t *testing.T) {
	if err := CheckKey("6NB6/mPLDnwJZIrYASFuEgJWmDqEzQZkbwqiR2JbYUM="); err != nil {
		t.Errorf("valid key refused: %v", err)
	}
	for name, bad := range map[string]string{
		"empty":              "",
		"short":              "AAAA",
		"newline injection":  "6NB6/mPLDnwJZIrYASFuEgJWmDqEzQZkbwqiR2JbYUM=\nevil",
		"not base64":         strings.Repeat("!", 44),
		"error message":      "wg: interface wg0 does not exist..............",
		"right length wrong": strings.Repeat("A", 43) + "!",
	} {
		if err := CheckKey(bad); err == nil {
			t.Errorf("%s: %q should have been refused", name, bad)
		}
	}
}

func TestParseStatus(t *testing.T) {
	got := parseStatus("150 peer\n\n152 peer locked proxied\n160 locked\n")
	want := map[string]VMState{
		"150": {Peer: true},
		"152": {Peer: true, Locked: true, Proxied: true},
		"160": {Locked: true},
	}
	if len(got) != len(want) {
		t.Fatalf("parseStatus = %v", got)
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s: %+v, want %+v", id, got[id], w)
		}
	}
}

func testCert(t *testing.T, isCA bool) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "mitmproxy"},
		NotBefore:             time.Now(),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  isCA,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// mpd-proxy is untrusted: only exactly one CA certificate may pass.
func TestCheckCACert(t *testing.T) {
	ca := testCert(t, true)
	got, err := CheckCACert(append(ca, '\n'))
	if err != nil || string(got) != string(ca) {
		t.Fatalf("valid CA refused: %v", err)
	}
	keyBlock := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("x")})
	for name, bad := range map[string][]byte{
		"empty":       nil,
		"leaf":        testCert(t, false),
		"two certs":   append(append([]byte{}, ca...), ca...),
		"cert + key":  append(append([]byte{}, ca...), keyBlock...),
		"key only":    keyBlock,
		"trailing sh": append(append([]byte{}, ca...), "rm -rf /\n"...),
		"garbage":     []byte("hello"),
	} {
		if _, err := CheckCACert(bad); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
