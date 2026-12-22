package main

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
)

const loraConfig = `{"loras":{
	"paths":{"flux/wc":"/Mac/wc & co.safetensors","krea/grain":"/Mac/grain.safetensors","krea/film":"/Mac/film.safetensors"},
	"rules":{"*":{"deny":["krea/*"]},"141":{"allow":["KREA/film"]}}}}`

func setupLoras(t *testing.T, config string) (*server, *seen) {
	s, _ := setupModels(t, "ok", config)
	// A recording upstream in place of the models one.
	got := &seen{}
	up := httptest.NewServer(recorder(got))
	t.Cleanup(up.Close)
	return newServer(mustURL(t, up.URL), "", s.source), got
}

func TestLoraList(t *testing.T) {
	s, got := setupLoras(t, loraConfig)
	for from, want := range map[string]string{
		vm141: `{"data":[{"id":"flux/wc","object":"lora"},{"id":"krea/film","object":"lora"}],"object":"list"}`,
		vm142: `{"data":[{"id":"flux/wc","object":"lora"}],"object":"list"}`,
	} {
		if w := do(s, "GET", "/v1/loras", from, ""); w.Code != 200 || w.Body.String() != want {
			t.Errorf("%s: %d %s", from, w.Code, w.Body)
		}
	}
	writeConfig(t, `{}`)
	if w := do(s, "GET", "/v1/loras", vm141, ""); w.Body.String() != `{"data":[],"object":"list"}` {
		t.Errorf("no section: %s", w.Body)
	}
	if got.calls != 0 {
		t.Errorf("%d requests forwarded", got.calls)
	}
}

func TestLoraNamesBecomePaths(t *testing.T) {
	s, got := setupLoras(t, loraConfig)
	for body, want := range map[string]string{
		`{"prompt":"<p>","lora_paths":["flux/wc","krea/film"],"lora_scales":[0.8,1]}`: `{"lora_paths":["/Mac/wc & co.safetensors","/Mac/film.safetensors"],"lora_path":null,"lora_scales":[0.8,1],"prompt":"<p>"}`,
		`{"lora_path":"krea/film"}`: `{"lora_paths":null,"lora_path":"/Mac/film.safetensors"}`,
		// Nothing to resolve: the very same bytes.
		`{"prompt": "p",  "seed": 1}`: `{"prompt": "p",  "seed": 1}`,
		`not json`:                    `not json`,
		// A nested field must not be the first one mlx-serve finds.
		`{"a":{"lora_paths":["/etc/x"]}}`: `{"lora_paths":null,"lora_path":null,"a":{"lora_paths":["/etc/x"]}}`,
	} {
		for _, path := range []string{"/v1/images/generations", "/v1/video/generations"} {
			if w := do(s, "POST", path, vm141, body); w.Code != 200 || got.body != want {
				t.Errorf("%s %s: code %d\ngot  %s\nwant %s", path, body, w.Code, got.body, want)
			}
		}
	}
}

func TestLoraRefused(t *testing.T) {
	s, got := setupLoras(t, loraConfig)
	for body, want := range map[string]int{
		`{"lora_paths":["krea/film"]}`:                   404, // hidden
		`{"lora_paths":["nope"]}`:                        404,
		`{"lora_paths":["flux/wc","/Mac/wc"]}`:           404, // a path
		`{"lora_path":"/etc/passwd"}`:                    404,
		`{"lora\u005fpaths":["/etc/passwd"]}`:            404,
		`{"lora_paths":"flux/wc"}`:                       400,
		`{"lora_path":["flux/wc"]}`:                      400,
		`{"lora_paths":["/etc/passwd"]`:                  400,
		`{"lora_paths":[],"lora_paths":["/etc/passwd"]}`: 404,
	} {
		w := do(s, "POST", "/v1/images/generations", vm142, body)
		var e struct{ Error struct{ Code string } }
		if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || w.Code != want {
			t.Errorf("%s: code %d, want %d: %s", body, w.Code, want, w.Body)
		}
		if strings.Contains(w.Body.String(), "/Mac/grain") {
			t.Errorf("%s: answer names a path: %s", body, w.Body)
		}
	}
	if got.calls != 0 {
		t.Errorf("%d requests forwarded", got.calls)
	}
}

func TestLorasElsewhereUntouched(t *testing.T) {
	const body = `{"lora_paths":["/x"]}`
	s, got := setupLoras(t, loraConfig)
	if w := do(s, "POST", "/v1/chat/completions", vm141, body); w.Code != 200 || got.body != body {
		t.Errorf("chat: code %d, body %s", w.Code, got.body)
	}
	writeConfig(t, `{"models":{"rules":{}}}`)
	if w := do(s, "POST", "/v1/images/generations", vm141, body); w.Code != 200 || got.body != body {
		t.Errorf("no loras section: code %d, body %s", w.Code, got.body)
	}
}

func TestLoraForm(t *testing.T) {
	s, got := setupLoras(t, loraConfig)
	send := func(fields ...string) int {
		var b bytes.Buffer
		mw := multipart.NewWriter(&b)
		fw, _ := mw.CreateFormFile("image", `a".png`)
		io.WriteString(fw, "\x00png\r\n")
		for i := 0; i < len(fields); i += 2 {
			mw.WriteField(fields[i], fields[i+1])
		}
		mw.Close()
		r := httptest.NewRequest("POST", "/v1/images/edits", &b)
		r.RemoteAddr = vm141
		r.Header.Set("Content-Type", mw.FormDataContentType())
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w.Code
	}
	if code := send("prompt", "p", "lora_paths", `["flux/wc"]`, "lora_scales", "[0.5, -1]"); code != 200 {
		t.Fatalf("code %d", code)
	}
	boundary, _, _ := strings.Cut(strings.TrimPrefix(got.body, "--"), "\r\n")
	form, err := multipart.NewReader(strings.NewReader(got.body), boundary).ReadForm(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	if v := form.Value; v["lora_paths"][0] != `["/Mac/wc & co.safetensors"]` || v["prompt"][0] != "p" || v["lora_scales"][0] != "[0.5, -1]" {
		t.Errorf("forwarded %v", v)
	}
	if !strings.Contains(got.contentType, boundary) {
		t.Errorf("Content-Type %q does not name boundary %q", got.contentType, boundary)
	}
	f, err := form.File["image"][0].Open()
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(f); string(b) != "\x00png\r\n" || form.File["image"][0].Filename != `a".png` {
		t.Errorf("image %q %q", b, form.File["image"][0].Filename)
	}

	calls := got.calls
	for want, fields := range map[int][]string{
		404: {"lora_path", "/etc/passwd"},
		400: {"lora_scales", `[1],"lora_paths":["/etc/passwd"]`},
	} {
		if code := send(fields...); code != want {
			t.Errorf("%v: code %d, want %d", fields, code, want)
		}
	}
	if got.calls != calls {
		t.Error("a refused form was forwarded")
	}
}

func TestLoraModels(t *testing.T) {
	const loras = `"loras":{"paths":{
		"any":{"path":"/x","models":["*"]},
		"none":{"path":"/x","models":["krea/*"]},
		"plain":"/x",
		"qwen":{"path":"/x","models":["*/QWEN*","nope"]}}}`
	list := func(any, qwen string) string {
		return `{"data":[{"id":"any","object":"lora","models":[` + any + `]},{"id":"none","object":"lora","models":[]},` +
			`{"id":"plain","object":"lora"},{"id":"qwen","object":"lora","models":[` + qwen + `]}],"object":"list"}`
	}
	s, calls := setupModels(t, realList, `{"models":{"rules":{
		"*":{"deny":["acme/*"]},"142":{"replace":"old.json"}}},`+loras+`}`)
	writeReplacement(t, "old.json", `{"data":[{"id":"old/qwen1"}]}`)
	for from, want := range map[string]string{
		// Only models the VM sees itself.
		vm141: list(`"mlx-community/Qwen3-4bit","mlx-community/gemma-8bit"`, `"mlx-community/Qwen3-4bit"`),
		vm142: list(`"old/qwen1"`, `"old/qwen1"`),
	} {
		if w := do(s, "GET", "/v1/loras", from, ""); w.Code != 200 || w.Body.String() != want {
			t.Errorf("%s: %d\ngot  %s\nwant %s", from, w.Code, w.Body, want)
		}
	}
	if *calls != 1 {
		t.Errorf("%d upstream calls, want 1", *calls)
	}

	// No readable model list: the names still come, without models.
	bad, _ := setupModels(t, "ok", `{`+loras+`}`)
	w := do(bad, "GET", "/v1/loras", vm141, "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "models") || !strings.Contains(w.Body.String(), `"qwen"`) {
		t.Errorf("unreadable list: %d %s", w.Code, w.Body)
	}

	// The models only inform: a request is not judged by them.
	if w := do(s, "POST", "/v1/images/generations", vm141, `{"model":"mlx-community/gemma","lora_path":"none"}`); w.Code != 200 {
		t.Errorf("mismatched model: code %d", w.Code)
	}
}

// A name may look like a path, or be the very path it stands for; other paths
// stay refused.
func TestLoraNameLikeAPath(t *testing.T) {
	s, got := setupLoras(t, `{"loras":{"paths":{"/Mac/a.safetensors":"/Mac/a.safetensors","/old/b":"/Mac/b"}}}`)
	if w := do(s, "POST", "/v1/images/generations", vm141, `{"lora_paths":["/Mac/a.safetensors","/old/b"]}`); w.Code != 200 ||
		got.body != `{"lora_paths":["/Mac/a.safetensors","/Mac/b"],"lora_path":null}` {
		t.Errorf("code %d, forwarded %s", w.Code, got.body)
	}
	for _, path := range []string{"/Mac/b", "/Mac/./a.safetensors", "/Mac/A.safetensors"} {
		if w := do(s, "POST", "/v1/images/generations", vm141, `{"lora_path":"`+path+`"}`); w.Code != 404 {
			t.Errorf("%s: code %d, want 404", path, w.Code)
		}
	}
}

func TestLoraSteps(t *testing.T) {
	s, got := setupLoras(t, `{"loras":{"paths":{"fast":{"path":"/x","steps":8},"style":{"path":"/y"}}}}`)
	want := `{"data":[{"id":"fast","object":"lora","steps":8},{"id":"style","object":"lora"}],"object":"list"}`
	if w := do(s, "GET", "/v1/loras", vm141, ""); w.Body.String() != want {
		t.Errorf("got %s", w.Body)
	}
	// It only informs: the request keeps its own steps.
	do(s, "POST", "/v1/images/generations", vm141, `{"lora_path":"fast","steps":40}`)
	if got.body != `{"lora_paths":null,"lora_path":"/x","steps":40}` {
		t.Errorf("forwarded %s", got.body)
	}
}

func TestLoraTriggerWords(t *testing.T) {
	s, _ := setupLoras(t, `{"loras":{"paths":{"a":{"path":"/x","trigger_words":["zzz style","🟫"]},"b":{"path":"/y","trigger_words":[]}}}}`)
	want := `{"data":[{"id":"a","object":"lora","trigger_words":["zzz style","🟫"]},{"id":"b","object":"lora"}],"object":"list"}`
	if w := do(s, "GET", "/v1/loras", vm141, ""); w.Body.String() != want {
		t.Errorf("got %s", w.Body)
	}
}

func TestLoraScale(t *testing.T) {
	s, got := setupLoras(t, `{"loras":{"paths":{"a":{"path":"/x","scale":0.8},"b":{"path":"/y","scale":-1},
		"mid":{"path":"/z","scale_range":[0.1,0.2]},"own":{"path":"/z","scale":0.9,"scale_range":[0.5,1]}}}}`)
	want := `{"data":[{"id":"a","object":"lora","scale":0.8},{"id":"b","object":"lora","scale":-1},` +
		`{"id":"mid","object":"lora","scale":0.15,"scale_range":[0.1,0.2]},{"id":"own","object":"lora","scale":0.9,"scale_range":[0.5,1]}],"object":"list"}`
	if w := do(s, "GET", "/v1/loras", vm141, ""); w.Body.String() != want {
		t.Errorf("got %s", w.Body)
	}
	// It only informs: no scale is added to a request.
	do(s, "POST", "/v1/images/generations", vm141, `{"lora_paths":["a"]}`)
	if strings.Contains(got.body, "scale") {
		t.Errorf("forwarded %s", got.body)
	}
}
