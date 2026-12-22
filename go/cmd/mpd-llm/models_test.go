package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutms/mpd-virt/go/internal/paths"
	"github.com/mutms/mpd-virt/go/internal/registry"
	"github.com/mutms/mpd-virt/go/internal/vmid"
)

const (
	vm141   = "10.161.0.41:5000"
	vm142   = "10.161.0.42:5000"
	unknown = "10.161.0.99:5000"
)

const realList = `{"object":"list","extra":{"a":"<b>"},"data":[` +
	`{"id":"mlx-community/Qwen3-4bit","meta":{"ctx":12345678901234567890}},` +
	`{"id":"mlx-community/gemma-8bit"},{"id":"acme/Qwen3-8bit"},{"id":"acme/other"}]}`

func setupModels(t *testing.T, list, config string) (*server, *int) {
	t.Helper()
	t.Setenv("MPD_VIRT_TEST_ROOT", t.TempDir())
	for id, addr := range map[string]string{"141": vm141, "142": vm142} {
		n, err := vmid.Parse(id)
		if err != nil {
			t.Fatal(err)
		}
		ip := netip.MustParseAddrPort(addr).Addr().String()
		if err := registry.Save(registry.Entry{ID: n, IP: ip}); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig(t, config)
	calls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("ETag", `"x"`)
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			w.Header().Set("Content-Encoding", "gzip")
			z := gzip.NewWriter(w)
			io.WriteString(z, list)
			z.Close()
			return
		}
		io.WriteString(w, list)
	}))
	t.Cleanup(up.Close)
	target, _ := url.Parse(up.URL)
	return newServer(target, "", netip.MustParsePrefix("10.161.0.0/16")), &calls
}

func writeConfig(t *testing.T, config string) {
	t.Helper()
	if config == "" {
		return
	}
	if err := os.WriteFile(paths.LLMConfig(), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeReplacement(t *testing.T, name, body string) {
	t.Helper()
	if err := os.MkdirAll(paths.LLMDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(paths.LLMDir(), name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// ids lists the models a VM sees, joined with spaces.
func ids(t *testing.T, s *server, from string) string {
	t.Helper()
	w := do(s, "GET", "/v1/models", from, "")
	var l struct{ Data []struct{ ID string } }
	if err := json.Unmarshal(w.Body.Bytes(), &l); w.Code != 200 || err != nil {
		t.Fatalf("code %d, %v: %s", w.Code, err, w.Body)
	}
	var out []string
	for _, m := range l.Data {
		out = append(out, m.ID)
	}
	return strings.Join(out, " ")
}

func TestPatterns(t *testing.T) {
	for _, c := range []struct {
		pattern, model string
		want           bool
	}{
		{"*", "a/b", true},
		{"mlx-community/*", "mlx-community/Qwen3", true},
		{"*/qwen*", "mlx-community/Qwen3", true},
		{"*/qwen*", "qwen3", false},
		{"qwen*", "mlx-community/Qwen3", false},
		{"*qwen*", "qwen3", true},
		{"*-4bit", "a/b-4bit", true},
		{"*-4bit", "a/b-4bit-x", false},
		{"a/b1.5", "a/b1.5", true},
		{"a/b1.5", "a/b1x5", false},
		{"[a]?", "a", false},
	} {
		if got := compile(c.pattern).MatchString(c.model); got != c.want {
			t.Errorf("%q matches %q = %t", c.pattern, c.model, got)
		}
	}
}

func TestModelRulesCascade(t *testing.T) {
	s, _ := setupModels(t, realList, `{"models":{"rules":{
		"*":   {"deny":["*"],"allow":["mlx-community/*","*/qwen*"]},
		"141": {"deny":["*-4bit"],"allow":["*/other"]}}}}`)
	const common = "mlx-community/Qwen3-4bit mlx-community/gemma-8bit acme/Qwen3-8bit"
	for from, want := range map[string]string{
		vm141:   "mlx-community/gemma-8bit acme/Qwen3-8bit acme/other",
		vm142:   common,
		unknown: common,
	} {
		if got := ids(t, s, from); got != want {
			t.Errorf("%s sees %q, want %q", from, got, want)
		}
	}

	// An edit applies without a restart; nothing visible is [], not null.
	writeConfig(t, `{"models":{"rules":{"*":{"deny":["*"]}}}}`)
	if w := do(s, "GET", "/v1/models", vm142, ""); !strings.Contains(w.Body.String(), `"data":[]`) {
		t.Errorf("deny all: %s", w.Body)
	}
}

func TestFilterKeepsTheRest(t *testing.T) {
	s, _ := setupModels(t, realList, `{"models":{"rules":{"*":{"deny":["acme/*","*gemma*"]}}}}`)
	r := httptest.NewRequest("GET", "/v1/models", nil)
	r.RemoteAddr = vm141
	r.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	want := `{"data":[{"id":"mlx-community/Qwen3-4bit","meta":{"ctx":12345678901234567890}}],"extra":{"a":"<b>"},"object":"list"}`
	if w.Body.String() != want {
		t.Errorf("got  %s\nwant %s", w.Body, want)
	}
	if h := w.Header(); h.Get("ETag") != "" || h.Get("Content-Encoding") != "" {
		t.Errorf("headers %v", h)
	}
}

func TestFilterSecondList(t *testing.T) {
	v := view{models: ruleSet{}.add(access{Deny: []string{"b"}})}
	out, shown, total, err := v.filter([]byte(`{"models":[{"name":"a"},{"model":"b"}],"data":[{"id":"a"},{"id":"b"},{"id":"c"}]}`))
	if err != nil || shown != 2 || total != 3 || string(out) != `{"data":[{"id":"a"},{"id":"c"}],"models":[{"name":"a"}]}` {
		t.Errorf("%s %d/%d %v", out, shown, total, err)
	}
}

func TestUnreadableListIsNotPassedOn(t *testing.T) {
	for _, list := range []string{"ok", `[]`, `{}`, `{"data":{}}`, `{"data":[{}]}`} {
		s, _ := setupModels(t, list, `{"models":{"rules":{"*":{"deny":["x"]}}}}`)
		if w := do(s, "GET", "/v1/models", vm141, ""); w.Code != http.StatusBadGateway {
			t.Errorf("%s: code %d, want 502", list, w.Code)
		}
	}
}

func TestNoRulesPassesListThrough(t *testing.T) {
	for _, config := range []string{"", `{}`, `{"models":{"rules":{"142":{"deny":["*"]}}}}`} {
		s, _ := setupModels(t, realList, config)
		w := do(s, "GET", "/v1/models", vm141, "")
		if w.Body.String() != realList || w.Header().Get("ETag") == "" {
			t.Errorf("config %q changed the list: %s", config, w.Body)
		}
	}
}

func TestReplacement(t *testing.T) {
	s, calls := setupModels(t, realList, `{"models":{"rules":{"*":{"replace":"old.json","deny":["acme/*"]},"142":{"replace":""}}}}`)
	const canned = "[ {\"id\": \"acme/x\"} ]\n"
	writeReplacement(t, "old.json", canned)
	w := do(s, "GET", "/v1/models", vm141, "")
	if w.Code != 200 || w.Body.String() != canned || *calls != 0 || w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("code %d, calls %d, body %q", w.Code, *calls, w.Body)
	}
	if got := ids(t, s, vm142); got != "mlx-community/Qwen3-4bit mlx-community/gemma-8bit" {
		t.Errorf("opted out VM sees %q", got)
	}
	if w := do(s, "POST", "/v1/completions", vm141, `{"model":"acme/x"}`); w.Code != 404 {
		t.Errorf("denied model with a replacement: code %d", w.Code)
	}
}

func TestHiddenModelRefused(t *testing.T) {
	s, calls := setupModels(t, "ok", `{"models":{"rules":{"141":{"deny":["acme/*"]}}}}`)
	w := do(s, "POST", "/v1/chat/completions", vm141, `{"model":"ACME/x"}`)
	var e struct{ Error struct{ Code string } }
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || w.Code != 404 || e.Error.Code != "model_not_found" || *calls != 0 {
		t.Errorf("code %d, calls %d, body %s", w.Code, *calls, w.Body)
	}
	for from, body := range map[string]string{vm141: `{"messages":[]}`, vm142: `{"model":"acme/x"}`} {
		if w := do(s, "POST", "/v1/chat/completions", from, body); w.Code != 200 {
			t.Errorf("%s %s: code %d", from, body, w.Code)
		}
	}

	for model, want := range map[string]int{"acme/x": 404, "other/x": 200} {
		var b bytes.Buffer
		mw := multipart.NewWriter(&b)
		fw, _ := mw.CreateFormFile("image", "a.png")
		io.WriteString(fw, "png")
		mw.WriteField("model", model)
		mw.Close()
		r := httptest.NewRequest("POST", "/v1/images/edits", &b)
		r.RemoteAddr = vm141
		r.Header.Set("Content-Type", mw.FormDataContentType())
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("multipart %s: code %d, want %d", model, w.Code, want)
		}
	}
}

func TestConfigErrors(t *testing.T) {
	s, calls := setupModels(t, realList, "")
	var out strings.Builder
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	for _, config := range []string{
		`{`, `{} {}`, `{"model":{}}`, `{"models":{"*":{}}}`,
		`{"loras":{"rules":{"14*":{}}}}`, `{"loras":{"rules":{"*":{"replace":"x"}}}}`,
		`{"loras":{"paths":{"a":"rel/x"}}}`, `{"loras":{"paths":{"":"/x"}}}`,
		`{"loras":{"paths":{"a":{"path":"/x","model":[]}}}}`, `{"loras":{"paths":{"a":{"models":["*"]}}}}`, `{"loras":{"paths":{"a":null}}}`,
		`{"loras":{"paths":{"a":{"path":"/x","trigger_words":[" "]}}}}`, `{"loras":{"paths":{"a":{"path":"/x","trigger_words":"w"}}}}`,
		`{"loras":{"paths":{"a":{"path":"/x","scale":"0.8"}}}}`,
		`{"loras":{"paths":{"a":{"path":"/x","scale_range":[0.5]}}}}`,
		`{"loras":{"paths":{"a":{"path":"/x","scale_range":[]}}}}`,
		`{"loras":{"paths":{"a":{"path":"/x","scale_range":[1,0.5]}}}}`,
		`{"loras":{"paths":{"a":{"path":"/x","scale_range":[0.5,1],"scale":1.2}}}}`,
		`{"loras":{"paths":{"a":{"path":"/x","scale_range":0.5}}}}`,
		`{"loras":{"paths":{"a":{"path":"/x","steps":0}}}}`, `{"loras":{"paths":{"a":{"path":"/x","steps":"8"}}}}`,
		`{"models":{"rules":{"*":{"denny":[]}}}}`,
		`{"models":{"rules":{"14*":{}}}}`, `{"models":{"rules":{"mpd-141":{}}}}`, `{"models":{"rules":{"99":{}}}}`,
		`{"models":{"rules":{"*":{"replace":"../x"}}}}`, `{"models":{"rules":{"*":{"replace":".."}}}}`,
	} {
		writeConfig(t, config)
		if _, err := loadConfig(); err == nil {
			t.Errorf("%s accepted", config)
		}
		for method, path := range map[string]string{"GET": "/v1/models", "POST": "/v1/completions"} {
			if w := do(s, method, path, vm141, "{}"); w.Code != 500 {
				t.Errorf("%s: %s code %d, want 500", config, path, w.Code)
			}
		}
	}
	writeConfig(t, `{"models":{"rules":{"*":{"replace":"missing.json"}}}}`)
	if w := do(s, "GET", "/v1/models", vm141, ""); w.Code != 500 || !strings.Contains(out.String(), "missing.json: no such file") {
		t.Errorf("missing replacement: code %d, log %s", w.Code, out.String())
	}
	if *calls != 0 {
		t.Errorf("%d requests forwarded", *calls)
	}
}

func TestLoadProgress(t *testing.T) {
	s, _ := setupModels(t, `{"loading":[{"id":"a/x","path":"/Users/me/x","progress":{"phase":"weights","done":1,"total":4}},{"id":"b/y","path":"/Users/me/y","progress":{}}]}`,
		`{"models":{"rules":{"142":{"deny":["a/*"]}}}}`)
	for from, want := range map[string]string{
		vm141: `{"loading":[{"id":"a/x","progress":{"phase":"weights","done":1,"total":4}},{"id":"b/y","progress":{}}]}`,
		vm142: `{"loading":[{"id":"b/y","progress":{}}]}`,
	} {
		if w := do(s, "GET", "/v1/load-progress", from, ""); w.Code != 200 || w.Body.String() != want {
			t.Errorf("%s: %d %s", from, w.Code, w.Body)
		}
	}
	idle, _ := setupModels(t, `{"loading":[]}`, "")
	if w := do(idle, "GET", "/v1/load-progress", vm141, ""); w.Body.String() != `{"loading":[]}` {
		t.Errorf("idle: %s", w.Body)
	}
}
