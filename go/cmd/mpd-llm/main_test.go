package main

import (
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/mutms/mpd-virt/go/internal/registry"
	"github.com/mutms/mpd-virt/go/internal/vmid"
)

type seen struct {
	method, path, auth, body string
	calls                    int
}

func setup(t *testing.T) (*server, *seen) { return setupToken(t, "secret") }

func setupToken(t *testing.T, token string) (*server, *seen) {
	t.Helper()
	t.Setenv("MPD_VIRT_TEST_ROOT", t.TempDir())
	got := &seen{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.method, got.path, got.auth, got.body = r.Method, r.URL.Path, r.Header.Get("Authorization"), string(b)
		got.calls++
		io.WriteString(w, "ok")
	}))
	t.Cleanup(up.Close)
	target, _ := url.Parse(up.URL)
	return newServer(target, token, netip.MustParsePrefix("10.161.0.0/16")), got
}

func do(s *server, method, target, from, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.RemoteAddr = from
	r.Header.Set("Authorization", "Bearer from-the-vm")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func TestAllowList(t *testing.T) {
	s, got := setup(t)
	cases := []struct {
		method, target string
		want           int
	}{
		{"GET", "/health", 200},
		{"GET", "/metrics", 200},
		{"POST", "/metrics", 405},
		{"GET", "/metrics.json", 200},
		{"POST", "/v1/video/generations", 200},
		{"GET", "/v1/video/generations", 405},
		{"POST", "/v1/images/generations", 200},
		{"POST", "/v1/images/edits", 200},
		{"GET", "/v1/images/edits", 405},
		{"GET", "/v1/models", 200},
		{"POST", "/v1/chat/completions", 200},
		{"POST", "/v1/completions", 200},
		{"GET", "/v1/models?x=1", 200},
		{"GET", "/v1/chat/completions", 405},
		{"POST", "/v1/models", 405},
		{"POST", "/v1/embeddings", 200},
		{"GET", "/v1/embeddings", 405},
		{"POST", "/v1/audio/speech", 403},
		{"GET", "/", 403},
		{"GET", "/v1/models/", 403},
		{"GET", "/v1//models", 403},
		{"GET", "/v1/%6dodels", 403},
		{"GET", "/v1/models/../admin", 403},
	}
	for _, c := range cases {
		before := got.calls
		w := do(s, c.method, c.target, "10.161.0.20:5000", "{}")
		if w.Code != c.want {
			t.Errorf("%s %s = %d, want %d", c.method, c.target, w.Code, c.want)
		}
		if forwarded := got.calls > before; forwarded != (c.want == 200) {
			t.Errorf("%s %s forwarded = %t", c.method, c.target, forwarded)
		}
	}
}

func TestSourceOutsideMpdnet(t *testing.T) {
	s, got := setup(t)
	if w := do(s, "GET", "/health", "192.168.1.5:5000", ""); w.Code != 403 || got.calls != 0 {
		t.Errorf("code %d, calls %d: want 403 and nothing forwarded", w.Code, got.calls)
	}
}

func TestTokenReplacedAndBodyKept(t *testing.T) {
	s, got := setup(t)
	body := `{"model":"m","stream":true,"messages":[]}`
	if w := do(s, "POST", "/v1/chat/completions", "10.161.0.20:5000", body); w.Code != 200 {
		t.Fatalf("code %d", w.Code)
	}
	if got.auth != "Bearer secret" {
		t.Errorf("upstream Authorization = %q, want the Mac's key", got.auth)
	}
	if got.body != body {
		t.Errorf("upstream body = %q, want %q", got.body, body)
	}
}

func TestNoTokenPassesAuthorization(t *testing.T) {
	s, got := setupToken(t, "")
	if w := do(s, "GET", "/v1/models", "10.161.0.20:5000", ""); w.Code != 200 {
		t.Fatalf("code %d", w.Code)
	}
	if got.auth != "Bearer from-the-vm" {
		t.Errorf("upstream Authorization = %q, want the VM's own", got.auth)
	}
}

func TestBodyTooLarge(t *testing.T) {
	s, got := setup(t)
	w := do(s, "POST", "/v1/completions", "10.161.0.20:5000", strings.Repeat("x", maxBody+1))
	if w.Code != http.StatusRequestEntityTooLarge || got.calls != 0 {
		t.Errorf("code %d, calls %d", w.Code, got.calls)
	}
}

func TestVMNames(t *testing.T) {
	t.Setenv("MPD_VIRT_TEST_ROOT", t.TempDir())
	id, err := vmid.Parse("222")
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Save(registry.Entry{ID: id, IP: "10.161.0.20"}); err != nil {
		t.Fatal(err)
	}
	v := &vmNames{}
	if got := v.lookup("10.161.0.20"); got != "mpd-222" {
		t.Errorf("lookup = %q, want mpd-222", got)
	}
	if got := v.lookup("10.161.0.99"); got != "10.161.0.99" {
		t.Errorf("unknown lookup = %q, want the address", got)
	}
}

func TestReadToken(t *testing.T) {
	dir := t.TempDir()
	if tok, err := readToken(dir+"/missing", false); err != nil || tok != "" {
		t.Errorf("missing optional file: %q, %v", tok, err)
	}
	if _, err := readToken(dir+"/missing", true); err == nil || !strings.Contains(err.Error(), "printf") {
		t.Errorf("missing required file: %v", err)
	}
	f := dir + "/tok"
	for body, ok := range map[string]bool{"abc\n": true, "  \n": false, "a\nb": false} {
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := readToken(f, false); (err == nil) != ok {
			t.Errorf("%q: err %v", body, err)
		}
	}
}

func TestDebugDumpRedacts(t *testing.T) {
	s, _ := setup(t)
	s.debug = true
	var out strings.Builder
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	do(s, "POST", "/v1/chat/completions", "10.161.0.20:5000", `{"model":"m"}`)
	got := out.String()
	for _, want := range []string{"--- 10.161.0.20 request", `{"model":"m"}`, "Bearer <redacted, 11 chars>", "--- 10.161.0.20 response 200", "\nok"} {
		if !strings.Contains(got, want) {
			t.Errorf("dump lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "from-the-vm") || strings.Contains(got, "secret") {
		t.Errorf("dump leaks a credential:\n%s", got)
	}
}
