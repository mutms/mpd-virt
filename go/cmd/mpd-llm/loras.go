package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/mutms/mpd-virt/go/internal/paths"
)

const lorasPath = "/v1/loras"

// takesLoras are the endpoints with LoRA fields. In any other request the
// same words are only data, such as a tool's schema. mlx-serve reads the
// fields for every kind of media, also where no model takes a LoRA.
var takesLoras = map[string]bool{
	"/v1/images/generations":      true,
	"/v1/images/edits":            true,
	"/v1/video/generations":       true,
	"/v1/audio/speech":            true,
	"/v1/audio/music-generations": true,
	"/v1/audio/sound-generations": true,
}

// scalesOnly is all that lora_scale and lora_scales may hold in a form:
// mlx-serve pastes both into JSON unchecked, where they could smuggle in a
// lora_paths of their own.
var scalesOnly = regexp.MustCompile(`^[-+0-9.eE,\s\[\]]*$`)

// loraFile is a LoRA on the Mac: in llm.json a path, or an object that also
// has patterns of the models it fits, its recommended scale and the range
// it works in, and the words that trigger it in a prompt. These only inform
// the VMs; upstream judges a request.
type loraFile struct {
	Path         string    `json:"path"`
	Models       []string  `json:"models"`
	Scale        *float64  `json:"scale"`
	ScaleRange   []float64 `json:"scale_range"` // from, to
	TriggerWords []string  `json:"trigger_words"`
}

func (l *loraFile) UnmarshalJSON(body []byte) error {
	if !bytes.HasPrefix(body, []byte("{")) {
		return json.Unmarshal(body, &l.Path)
	}
	type plain loraFile // without this method
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	err := dec.Decode((*plain)(l))
	if err == nil {
		return nil
	}
	// Offsets count from this object, not the file: show the object instead.
	msg := err.Error()
	var wrongType *json.UnmarshalTypeError
	if errors.As(err, &wrongType) {
		msg = fmt.Sprintf("%q has the wrong type: %s", wrongType.Field, wrongType.Value)
	}
	return fmt.Errorf("LoRA %s: %s", body, strings.TrimPrefix(msg, "json: "))
}

// defaultScale is the recommended scale: the one given, else the middle of the
// range, else none.
func (l loraFile) defaultScale() *float64 {
	if l.Scale != nil || len(l.ScaleRange) != 2 {
		return l.Scale
	}
	// Rounded, so that 0.1 and 0.2 give 0.15 and not 0.15000000000000002.
	mid := math.Round((l.ScaleRange[0]+l.ScaleRange[1])/2*1000) / 1000
	return &mid
}

// checkScale finds mistakes in the scale fields.
func (l loraFile) checkScale() error {
	r := l.ScaleRange
	if r == nil {
		return nil
	}
	if len(r) != 2 || r[0] >= r[1] {
		return errors.New("scale_range must be [from, to], the lower number first")
	}
	if l.Scale != nil && (*l.Scale < r[0] || *l.Scale > r[1]) {
		return errors.New("scale is outside scale_range")
	}
	return nil
}

// loraNotFound is a LoRA the VM may not use: hidden, unknown, or a path.
type loraNotFound string

func (e loraNotFound) Error() string {
	return fmt.Sprintf("The LoRA `%s` does not exist or you do not have access to it.", string(e))
}

// loraNames lists the names the VM may use, sorted.
func (v view) loraNames() []string {
	names := []string{}
	for name := range v.loraPaths {
		if v.loras.visible(name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// loraPath is the Mac's path behind a name.
func (v view) loraPath(name string) (string, error) {
	lora, ok := v.loraPaths[name]
	if !ok || !v.loras.visible(name) {
		return "", loraNotFound(name)
	}
	return lora.Path, nil
}

// serveLoras answers GET /v1/loras, in the shape of /v1/models: names, no
// paths, and the VM's models each one fits. Without "models" that is not
// known: llm.json does not say, or the model list could not be read, which is
// returned as an error for the log.
func (s *server) serveLoras(w http.ResponseWriter, r *http.Request, v view) error {
	type entry struct {
		ID           string    `json:"id"`
		Object       string    `json:"object"`
		Models       *[]string `json:"models,omitempty"`
		Scale        *float64  `json:"scale,omitempty"`
		ScaleRange   []float64 `json:"scale_range,omitempty"`
		TriggerWords []string  `json:"trigger_words,omitempty"`
	}
	var (
		models  []string
		listErr error
		listed  bool
	)
	data := []entry{}
	for _, name := range v.loraNames() {
		l := v.loraPaths[name]
		e := entry{ID: name, Object: "lora", Scale: l.defaultScale(), ScaleRange: l.ScaleRange, TriggerWords: l.TriggerWords}
		if patterns := l.Models; patterns != nil {
			if !listed {
				models, listErr = s.modelsFor(r, v)
				listed = true
			}
			if listErr == nil {
				fits := matching(patterns, models)
				e.Models = &fits
			}
		}
		data = append(data, e)
	}
	body, _ := marshal(map[string]any{"object": "list", "data": data})
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
	return listErr
}

// matching returns the models that match any of the patterns.
func matching(patterns, models []string) []string {
	out := []string{}
	for _, m := range models {
		for _, p := range patterns {
			if compile(p).MatchString(m) {
				out = append(out, m)
				break
			}
		}
	}
	return out
}

// modelsFor lists the model ids the VM gets from GET /v1/models.
func (s *server) modelsFor(r *http.Request, v view) ([]string, error) {
	if v.replace != "" {
		body, err := os.ReadFile(filepath.Join(paths.LLMDir(), v.replace))
		if err != nil {
			return nil, err
		}
		return modelIDs(body)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.target.JoinPath(modelsPath).String(), nil)
	if err != nil {
		return nil, err
	}
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	} else if auth := r.Header.Get("Authorization"); auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("model list: upstream answered %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, err
	}
	all, err := modelIDs(body)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, id := range all {
		if v.models.visible(id) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// refuseLora answers a request whose LoRA fields cannot be forwarded.
func refuseLora(w http.ResponseWriter, err error) {
	var missing loraNotFound
	if errors.As(err, &missing) {
		writeError(w, http.StatusNotFound, "lora_not_found", err.Error())
		return
	}
	writeError(w, http.StatusBadRequest, "invalid_lora", err.Error())
}

// resolveLoras puts the Mac's paths in place of the names in a request body.
// It returns the names used, and the body and content type to forward.
func (v view) resolveLoras(contentType string, body []byte) (names []string, newType string, out []byte, err error) {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err == nil && mediaType == "multipart/form-data" {
		if !bytes.Contains(body, []byte("lora_")) {
			return nil, contentType, body, nil
		}
		return v.resolveForm(params["boundary"], body)
	}
	names, out, err = v.resolveJSON(body)
	return names, contentType, out, err
}

func (v view) resolveJSON(body []byte) (names []string, out []byte, err error) {
	mentioned := bytes.Contains(body, []byte("lora_path"))
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		if mentioned {
			return nil, nil, fmt.Errorf("cannot read the request body: %w", err)
		}
		return nil, body, nil // no LoRA; upstream judges the rest
	}
	_, many := top["lora_paths"]
	_, one := top["lora_path"]
	if !mentioned && !many && !one {
		return nil, body, nil
	}

	names, list, err := v.resolveList(top["lora_paths"])
	if err != nil {
		return nil, nil, err
	}
	single := json.RawMessage("null")
	if raw := top["lora_path"]; !isNull(raw) {
		var name string
		if err := json.Unmarshal(raw, &name); err != nil {
			return nil, nil, errors.New("'lora_path' must be a string")
		}
		path, err := v.loraPath(name)
		if err != nil {
			return nil, nil, err
		}
		names = append(names, name)
		if single, err = marshal(path); err != nil {
			return nil, nil, err
		}
	}
	delete(top, "lora_paths")
	delete(top, "lora_path")
	rest, err := marshal(top)
	if err != nil {
		return nil, nil, err
	}

	// mlx-serve takes the first "lora_paths" anywhere in the text, nested
	// ones included, so ours come first, as null when there are none.
	var b bytes.Buffer
	fmt.Fprintf(&b, `{"lora_paths":%s,"lora_path":%s`, list, single)
	if len(top) > 0 {
		b.WriteByte(',')
	}
	b.Write(rest[1:])
	return names, b.Bytes(), nil
}

// resolveList turns a JSON array of names into one of paths; null stays.
func (v view) resolveList(raw json.RawMessage) (names []string, out json.RawMessage, err error) {
	if isNull(raw) {
		return nil, json.RawMessage("null"), nil
	}
	if err := json.Unmarshal(raw, &names); err != nil {
		return nil, nil, errors.New("'lora_paths' must be a JSON array of strings")
	}
	list := make([]string, len(names))
	for i, name := range names {
		if list[i], err = v.loraPath(name); err != nil {
			return nil, nil, err
		}
	}
	out, err = marshal(list)
	return names, out, err
}

func isNull(raw json.RawMessage) bool {
	return len(raw) == 0 || string(raw) == "null"
}

// resolveForm writes the form anew, so upstream sees the same part names and
// boundaries that were checked here.
func (v view) resolveForm(boundary string, body []byte) (names []string, newType string, out []byte, err error) {
	quote := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\r", "", "\n", "")
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	mr := multipart.NewReader(bytes.NewReader(body), boundary)
	for {
		part, err := mr.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", nil, fmt.Errorf("cannot read the form: %w", err)
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return nil, "", nil, fmt.Errorf("cannot read the form: %w", err)
		}
		name := part.FormName()
		switch {
		case name == "":
			return nil, "", nil, errors.New("cannot read the form: a part without a name")
		case len(data) == 0:
		case name == "lora_paths":
			used, list, err := v.resolveList(data)
			if err != nil {
				return nil, "", nil, err
			}
			names, data = append(names, used...), list
		case name == "lora_path":
			path, err := v.loraPath(string(data))
			if err != nil {
				return nil, "", nil, err
			}
			names, data = append(names, string(data)), []byte(path)
		case (name == "lora_scale" || name == "lora_scales") && !scalesOnly.Match(data):
			return nil, "", nil, fmt.Errorf("'%s' must hold numbers", name)
		}

		h := textproto.MIMEHeader{}
		disposition := fmt.Sprintf(`form-data; name="%s"`, quote.Replace(name))
		if f := part.FileName(); f != "" {
			disposition += fmt.Sprintf(`; filename="%s"`, quote.Replace(f))
		}
		h.Set("Content-Disposition", disposition)
		for _, k := range []string{"Content-Type", "Content-Transfer-Encoding"} {
			if val := part.Header.Get(k); val != "" {
				h.Set(k, val)
			}
		}
		pw, err := mw.CreatePart(h)
		if err != nil {
			return nil, "", nil, err
		}
		if _, err := pw.Write(data); err != nil {
			return nil, "", nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, "", nil, err
	}
	return names, mw.FormDataContentType(), b.Bytes(), nil
}
