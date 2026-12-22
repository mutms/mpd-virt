package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/mutms/mpd-virt/go/internal/paths"
	"github.com/mutms/mpd-virt/go/internal/vmid"
)

const (
	modelsPath   = "/v1/models"
	progressPath = "/v1/load-progress"
)

// allVMs is the llm.json key whose rules apply to every VM.
const allVMs = "*"

// llmConfig mirrors ~/.mpd-virt/llm.json. Both rules maps are keyed by "*" or
// a VM id. Without a loras section LoRA fields pass through as they are.
type llmConfig struct {
	Models struct {
		Rules map[string]modelRules `json:"rules"`
	} `json:"models"`
	Loras *struct {
		Paths map[string]loraFile `json:"paths"` // by the name VMs use
		Rules map[string]access   `json:"rules"`
	} `json:"loras"`
}

// access is what one key hides, then shows again, by pattern.
type access struct {
	Deny  []string `json:"deny"`
	Allow []string `json:"allow"`
}

// modelRules adds a file in ~/.mpd-virt/llm/ served in place of the real
// list. An empty Replace is not an absent one: it undoes that of "*".
type modelRules struct {
	access
	Replace *string `json:"replace"`
}

// loadConfig reads llm.json. A missing file is the zero config; any mistake
// in it is an error, so a typo never silently shows a VM the wrong models.
func loadConfig() (llmConfig, error) {
	file := paths.LLMConfig()
	body, err := os.ReadFile(file)
	if err != nil {
		if os.IsNotExist(err) {
			return llmConfig{}, nil
		}
		return llmConfig{}, err
	}
	var c llmConfig
	if err := decodeStrict(body, &c); err != nil {
		return llmConfig{}, fmt.Errorf("%s: %w", file, err)
	}
	for key, rules := range c.Models.Rules {
		if err := checkKey(key); err != nil {
			return llmConfig{}, fmt.Errorf("%s: models: %w", file, err)
		}
		if r := rules.Replace; r != nil && *r != "" && (*r != filepath.Base(*r) || *r == "." || *r == "..") {
			return llmConfig{}, fmt.Errorf("%s: replace %q must be the name of a file in %s", file, *r, paths.LLMDir())
		}
	}
	if c.Loras == nil {
		return c, nil
	}
	for key := range c.Loras.Rules {
		if err := checkKey(key); err != nil {
			return llmConfig{}, fmt.Errorf("%s: loras: %w", file, err)
		}
	}
	for name, lora := range c.Loras.Paths {
		if name == "" {
			return llmConfig{}, fmt.Errorf("%s: loras: a name must not be empty", file)
		}
		if !filepath.IsAbs(lora.Path) {
			return llmConfig{}, fmt.Errorf("%s: loras: %q needs an absolute path, not %q", file, name, lora.Path)
		}
		if lora.Steps != nil && *lora.Steps < 1 {
			return llmConfig{}, fmt.Errorf("%s: loras: %q: steps must be at least 1", file, name)
		}
		if err := lora.checkScale(); err != nil {
			return llmConfig{}, fmt.Errorf("%s: loras: %q: %w", file, name, err)
		}
		for _, w := range lora.TriggerWords {
			if strings.TrimSpace(w) == "" {
				return llmConfig{}, fmt.Errorf("%s: loras: %q: a trigger word is empty", file, name)
			}
		}
	}
	return c, nil
}

func checkKey(key string) error {
	if key == allVMs {
		return nil
	}
	if _, err := vmid.Parse(key); err != nil {
		return fmt.Errorf("rules key %q must be \"*\" or a VM id: %w", key, err)
	}
	return nil
}

// view is what llm.json means for one VM.
type view struct {
	models    ruleSet
	replace   string // the file served as the model list, if any
	loras     ruleSet
	loraPaths map[string]loraFile // nil without a loras section
}

// ruleSet is every rule that applies to a VM, in order.
type ruleSet []rule

type rule struct {
	pattern *regexp.Regexp
	show    bool
}

// view merges the rules of "*" with the VM's own; id is not a VM's for an
// address that belongs to no registered VM.
func (c llmConfig) view(id string) view {
	var v view
	for _, key := range []string{allVMs, id} {
		r := c.Models.Rules[key]
		v.models = v.models.add(r.access)
		if r.Replace != nil {
			v.replace = *r.Replace
		}
		if c.Loras != nil {
			v.loras = v.loras.add(c.Loras.Rules[key])
		}
	}
	if c.Loras != nil {
		v.loraPaths = c.Loras.Paths
		if v.loraPaths == nil {
			v.loraPaths = map[string]loraFile{}
		}
	}
	return v
}

func (s ruleSet) add(a access) ruleSet {
	for _, p := range a.Deny {
		s = append(s, rule{compile(p), false})
	}
	for _, p := range a.Allow {
		s = append(s, rule{compile(p), true})
	}
	return s
}

// compile turns a pattern into a match of the whole id or name, ignoring case.
// Only * is special, and unlike in path.Match it matches "/" too.
func compile(pattern string) *regexp.Regexp {
	return regexp.MustCompile(`(?is)^` + strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, `.*`) + `$`)
}

// visible reports whether the VM may see a model or LoRA: yes unless a rule says
// otherwise, and the last matching rule decides.
func (s ruleSet) visible(id string) bool {
	show := true
	for _, r := range s {
		if r.pattern.MatchString(id) {
			show = r.show
		}
	}
	return show
}

// filter drops hidden models from a /v1/models body and counts what is left.
// Everything else in it stays. Some servers (llama.cpp) list the models a
// second time under "models"; both lists are filtered, the first is counted.
func (v view) filter(body []byte) (out []byte, shown, total int, err error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, 0, 0, fmt.Errorf("model list: %w", err)
	}
	found := false
	for _, key := range []string{"data", "models"} {
		raw, ok := top[key]
		if !ok {
			continue
		}
		var entries []json.RawMessage
		if err := json.Unmarshal(raw, &entries); err != nil {
			return nil, 0, 0, fmt.Errorf("model list: %q: %w", key, err)
		}
		kept := []json.RawMessage{}
		for _, e := range entries {
			id, err := modelID(e)
			if err != nil {
				return nil, 0, 0, fmt.Errorf("model list: %q: %w", key, err)
			}
			if v.models.visible(id) {
				kept = append(kept, e)
			}
		}
		if !found {
			found, shown, total = true, len(kept), len(entries)
		}
		if top[key], err = marshal(kept); err != nil {
			return nil, 0, 0, err
		}
	}
	if !found {
		return nil, 0, 0, errors.New(`model list: no "data" in it`)
	}
	out, err = marshal(top)
	return out, shown, total, err
}

// modelID is the id of an entry in a model list.
func modelID(entry json.RawMessage) (string, error) {
	var m struct{ ID, Model, Name string }
	if err := json.Unmarshal(entry, &m); err != nil {
		return "", err
	}
	for _, id := range []string{m.ID, m.Model, m.Name} {
		if id != "" {
			return id, nil
		}
	}
	return "", errors.New("entry without an id")
}

// modelIDs lists the ids in a /v1/models body.
func modelIDs(body []byte) ([]string, error) {
	var top struct{ Data, Models []json.RawMessage }
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, fmt.Errorf("model list: %w", err)
	}
	entries := top.Data
	if entries == nil {
		entries = top.Models
	}
	if entries == nil {
		return nil, errors.New(`model list: no "data" in it`)
	}
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		id, err := modelID(e)
		if err != nil {
			return nil, fmt.Errorf("model list: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// marshal is json.Marshal without its escaping of <, > and &.
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// filterProgress drops hidden models from a /v1/load-progress body, and from
// the others their path on the Mac.
func (v view) filterProgress(body []byte) ([]byte, error) {
	var top struct {
		Loading []map[string]json.RawMessage `json:"loading"`
	}
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, fmt.Errorf("load progress: %w", err)
	}
	kept := []map[string]json.RawMessage{}
	for _, e := range top.Loading {
		var id string
		if err := json.Unmarshal(e["id"], &id); err != nil {
			return nil, fmt.Errorf("load progress: entry id: %w", err)
		}
		if v.models.visible(id) {
			delete(e, "path")
			kept = append(kept, e)
		}
	}
	return marshal(map[string]any{"loading": kept})
}

// filterResponse applies the VM's rules to upstream's model list and load
// progress; every other response passes as it is.
func filterResponse(resp *http.Response) error {
	info, ok := resp.Request.Context().Value(infoKey{}).(*reqInfo)
	if !ok || !info.filtering || resp.StatusCode != http.StatusOK {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	resp.Body.Close()
	if err != nil {
		return err
	}
	if len(body) > maxBody {
		return errors.New("response too large to filter")
	}
	if info.progress {
		body, err = info.view.filterProgress(body)
	} else {
		var shown, total int
		body, shown, total, err = info.view.filter(body)
		if err == nil {
			info.models = fmt.Sprintf("%d/%d", shown, total)
		}
	}
	if err != nil {
		return err
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	resp.TransferEncoding = nil
	resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
	resp.Header.Del("ETag") // it was the unfiltered list's
	return nil
}

// serveReplacement answers with a file from ~/.mpd-virt/llm/, byte for byte.
func serveReplacement(w http.ResponseWriter, name string) error {
	body, err := os.ReadFile(filepath.Join(paths.LLMDir(), name))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
	return nil
}

// modelNotFound answers as OpenAI does for a model that does not exist.
func modelNotFound(w http.ResponseWriter, model string) {
	writeError(w, http.StatusNotFound, "model_not_found",
		fmt.Sprintf("The model `%s` does not exist or you do not have access to it.", model))
}

// writeError answers with an error in OpenAI's format.
func writeError(w http.ResponseWriter, status int, code, message string) {
	body, _ := marshal(map[string]any{"error": map[string]any{
		"message": message,
		"type":    "invalid_request_error",
		"param":   nil,
		"code":    code,
	}})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// peekBody finds the model and stream fields of a JSON or multipart body.
// Upstream judges the body: what cannot be read here is left empty.
func peekBody(contentType string, body []byte) (model string, stream bool) {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType != "multipart/form-data" {
		var peek struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		_ = json.Unmarshal(body, &peek)
		return peek.Model, peek.Stream
	}
	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	for {
		part, err := mr.NextPart()
		if err != nil {
			return model, stream
		}
		switch part.FormName() {
		case "model":
			v, _ := io.ReadAll(part)
			model = string(v)
		case "stream":
			v, _ := io.ReadAll(part)
			stream, _ = strconv.ParseBool(string(v))
		}
	}
}
