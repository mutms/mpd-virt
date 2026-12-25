// Command mpd-llm forwards HTTP from the mpd VMs to an LLM server on the Mac.
//
// It listens on the Mac's own mpdnet address (10.161.0.1), the one address
// the VMs share a link with, and proxies a short allow-list of endpoints to
// a server that listens on loopback only (mlx-serve on 127.0.0.1:11234 by
// default). When ~/.mpd-virt/llm-token exists, its API key is added here
// in place of whatever Authorization a VM sends, so the key never enters a
// VM; without it, requests pass through as they are. ~/.mpd-virt/llm.json can
// hide models from the VMs or replace the model list, for testing, and gives
// LoRA files names the VMs use in place of their paths. Each request is logged with the VM it came from. It runs in the foreground
// until Ctrl-C.
//
// mpd's firewall in a managed VM lets the VM reach 10.161.0.1:11234 and
// nothing else on the Mac but ssh's replies.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mutms/mpd-virt/go/internal/paths"
	"github.com/mutms/mpd-virt/go/internal/registry"
)

// version is stamped at build time via -ldflags.
var version = "dev"

// allowed maps each forwarded path to its one method. Paths match exactly:
// no prefixes, no trailing slash, no percent-encoding.
var allowed = map[string]string{
	"/health":                     http.MethodGet,
	"/metrics":                    http.MethodGet,
	"/metrics.json":               http.MethodGet,
	modelsPath:                    http.MethodGet,
	lorasPath:                     http.MethodGet, // answered here
	progressPath:                  http.MethodGet,
	"/v1/models/rescan":           http.MethodPost,
	"/v1/chat/completions":        http.MethodPost,
	"/v1/completions":             http.MethodPost,
	"/v1/embeddings":              http.MethodPost,
	"/v1/images/generations":      http.MethodPost,
	"/v1/images/edits":            http.MethodPost,
	"/v1/video/generations":       http.MethodPost,
	"/v1/audio/speech":            http.MethodPost,
	"/v1/audio/music-generations": http.MethodPost,
	"/v1/audio/sound-generations": http.MethodPost,
}

// maxBody caps a request body: it is read whole to log the model.
const maxBody = 16 << 20

// mpdnet is where the VMs are; nothing else may use the proxy.
var mpdnet = netip.MustParsePrefix("10.161.0.0/16")

func main() {
	listen := flag.String("listen", "10.161.0.1:11234", "address the VMs connect to")
	upstream := flag.String("upstream", "http://127.0.0.1:11234", "LLM server on the Mac")
	tokenFile := flag.String("token-file", paths.LLMToken(), "file holding the upstream API key (optional unless given)")
	debug := flag.Bool("debug", false, "also print every request and response in full (the key redacted)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("mpd-llm", version)
		return
	}
	// The default token file is optional; one named on the command line
	// must exist.
	tokenRequired := false
	flag.Visit(func(f *flag.Flag) { tokenRequired = tokenRequired || f.Name == "token-file" })

	if err := run(*listen, *upstream, *tokenFile, tokenRequired, *debug); err != nil {
		fmt.Fprintln(os.Stderr, "mpd-llm:", err)
		os.Exit(1)
	}
}

func run(listen, upstream, tokenFile string, tokenRequired, debug bool) error {
	target, err := url.Parse(upstream)
	if err != nil || target.Scheme == "" || target.Host == "" {
		return fmt.Errorf("bad --upstream %q", upstream)
	}
	paths.EnsurePrivate()
	token, err := readToken(tokenFile, tokenRequired)
	if err != nil {
		return err
	}
	if token == "" {
		log.Printf("no %s: requests pass through with their own Authorization", tokenFile)
	} else {
		log.Printf("adding the API key from %s", tokenFile)
	}
	conf, err := loadConfig()
	if err != nil {
		return err
	}
	if len(conf.Models.Rules) > 0 || conf.Loras != nil {
		log.Printf("model and LoRA rules from %s", paths.LLMConfig())
	}

	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return fmt.Errorf("%w\n(10.161.0.1 exists only while the mpdnet bridge is up: is mpd-gw running?)", err)
	}

	handler := newServer(target, token, mpdnet)
	handler.debug = debug
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	log.Printf("forwarding http://%s -> %s (Ctrl-C to stop)", ln.Addr(), target)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	stop() // a second Ctrl-C kills at once

	log.Print("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		srv.Close() // streams still open: cut them
	}
	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// readToken returns the key in file, or "" when the file is absent and not
// required.
func readToken(file string, required bool) (string, error) {
	body, err := os.ReadFile(file)
	if err != nil {
		if os.IsNotExist(err) && !required {
			return "", nil
		}
		if os.IsNotExist(err) {
			return "", fmt.Errorf("no API key: write it to %s first:\n  printf %%s \"$KEY\" > %s && chmod 600 %s", file, file, file)
		}
		return "", err
	}
	token := strings.TrimSpace(string(body))
	if token == "" || strings.ContainsAny(token, "\r\n") {
		return "", fmt.Errorf("%s must hold the API key on one line", file)
	}
	return token, nil
}

type server struct {
	proxy  *httputil.ReverseProxy
	target *url.URL
	token  string // the Mac's key, replaces the VM's Authorization
	source netip.Prefix
	names  *vmNames
	debug  bool // dump requests and responses
}

func newServer(target *url.URL, token string, source netip.Prefix) *server {
	return &server{
		proxy:  newProxy(target, token),
		source: source,
		names:  &vmNames{},
		target: target,
		token:  token,
	}
}

func newProxy(target *url.URL, token string) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		// Rewrite starts from a copy without hop-by-hop and X-Forwarded-*
		// headers. With a key, the Mac's replaces the VM's Authorization;
		// without, the VM's passes as it is.
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target) // also sets Host to the upstream's
			r.SetXForwarded()
			if token != "" {
				r.Out.Header.Set("Authorization", "Bearer "+token)
			}
			if info, ok := r.In.Context().Value(infoKey{}).(*reqInfo); ok && info.filtering {
				// Ask for a full answer filterResponse can read: without
				// Accept-Encoding the transport decompresses by itself.
				for _, h := range []string{"Accept-Encoding", "If-None-Match", "If-Modified-Since", "Range"} {
					r.Out.Header.Del(h)
				}
			}
		},
		ModifyResponse: filterResponse,
		// Flush every write: completions stream as server-sent events.
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if info, ok := r.Context().Value(infoKey{}).(*reqInfo); ok {
				info.err = err
			}
			http.Error(w, "mpd-llm: upstream unavailable", http.StatusBadGateway)
		},
	}
}

type infoKey struct{}

// reqInfo collects what the log line reports beyond method, path and status.
type reqInfo struct {
	deny   bool
	model  string
	stream bool
	gone   bool // the client went away first
	err    error
	body   []byte

	view      view
	filtering bool     // filterResponse has work to do on the answer
	progress  bool     // ... which is load progress, not a model list
	models    string   // shown/total after filtering
	loras     []string // the LoRA names in the request
	replaced  string   // the file served as the model list
	loraErr   error    // why the LoRA fields were refused
	confErr   error    // llm.json or a replacement file is unusable
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
	if s.debug {
		sw.capture = &bytes.Buffer{}
	}
	info := &reqInfo{}
	who := r.RemoteAddr
	defer func() {
		if r.Context().Err() != nil {
			info.gone = true
		}
		logLine(who, r, sw, info, time.Since(start))
		if s.debug {
			dumpResponse(who, sw)
		}
	}()

	src, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !s.source.Contains(src.Addr().Unmap()) {
		info.deny = true
		http.Error(sw, "mpd-llm: not from an mpd VM", http.StatusForbidden)
		return
	}
	// Web pages must not get in, least of all with the Mac's key added: not
	// from the Mac's own browser, whose address here is the one we listen on,
	// nor from one in a VM, which names the page's site in Origin.
	if local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr); ok && local.AddrPort().Addr().Unmap() == src.Addr().Unmap() {
		info.deny = true
		http.Error(sw, "mpd-llm: only for the VMs; on this machine use the LLM server directly", http.StatusForbidden)
		return
	}
	who = s.names.lookup(src.Addr().Unmap().String())
	if r.Header.Get("Origin") != "" {
		info.deny = true
		http.Error(sw, "mpd-llm: not for web pages: call it from a server", http.StatusForbidden)
		return
	}

	method, ok := allowed[r.URL.Path]
	if !ok || r.URL.RawPath != "" {
		info.deny = true
		http.Error(sw, fmt.Sprintf("mpd-llm: %s %s not allowed", r.Method, r.URL.Path), http.StatusForbidden)
		return
	}
	if r.Method != method {
		info.deny = true
		sw.Header().Set("Allow", method)
		http.Error(sw, fmt.Sprintf("mpd-llm: %s %s not allowed, only %s", r.Method, r.URL.Path, method), http.StatusMethodNotAllowed)
		return
	}

	if r.Method == http.MethodPost {
		body, err := io.ReadAll(http.MaxBytesReader(sw, r.Body, maxBody))
		if err != nil {
			info.deny = true
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				http.Error(sw, "mpd-llm: request body too large", http.StatusRequestEntityTooLarge)
			} else {
				http.Error(sw, "mpd-llm: cannot read request body", http.StatusBadRequest)
			}
			return
		}
		info.model, info.stream = peekBody(r.Header.Get("Content-Type"), body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		info.body = body
	}
	if s.debug {
		dumpRequest(who, r, info.body, s.token != "")
	}

	if r.Method == http.MethodPost || r.URL.Path == modelsPath || r.URL.Path == lorasPath || r.URL.Path == progressPath {
		// Read every time, so an edit applies at once.
		conf, err := loadConfig()
		if err != nil {
			info.confErr = err
			http.Error(sw, "mpd-llm: bad llm.json on the Mac, see mpd-llm's log", http.StatusInternalServerError)
			return
		}
		id, _ := strings.CutPrefix(who, "mpd-")
		info.view = conf.view(id)
	}
	switch {
	case r.URL.Path == lorasPath:
		info.err = s.serveLoras(sw, r, info.view)
		return
	case r.URL.Path == modelsPath && info.view.replace != "":
		info.replaced = info.view.replace
		if err := serveReplacement(sw, info.replaced); err != nil {
			info.confErr = err
			http.Error(sw, "mpd-llm: cannot read the replacement model list, see mpd-llm's log", http.StatusInternalServerError)
		}
		return
	case r.URL.Path == modelsPath:
		info.filtering = len(info.view.models) > 0
	case r.URL.Path == progressPath:
		info.filtering, info.progress = true, true
	case info.model != "" && !info.view.models.visible(info.model):
		info.deny = true
		modelNotFound(sw, info.model)
		return
	}
	if takesLoras[r.URL.Path] && info.view.loraPaths != nil {
		names, contentType, body, err := info.view.resolveLoras(r.Header.Get("Content-Type"), info.body)
		if err != nil {
			info.deny = true
			info.loraErr = err
			refuseLora(sw, err)
			return
		}
		info.loras = names
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
	}

	s.proxy.ServeHTTP(sw, r.WithContext(context.WithValue(r.Context(), infoKey{}, info)))
}

func logLine(who string, r *http.Request, sw *statusWriter, info *reqInfo, d time.Duration) {
	var b strings.Builder
	if info.deny {
		b.WriteString("DENY ")
	}
	fmt.Fprintf(&b, "%s %s %q", who, r.Method, r.URL.Path)
	if info.model != "" {
		fmt.Fprintf(&b, " model=%q", info.model)
	}
	if r.Method == http.MethodPost && !info.deny {
		fmt.Fprintf(&b, " stream=%t", info.stream)
	}
	if len(info.loras) > 0 {
		fmt.Fprintf(&b, " loras=%q", info.loras)
	}
	if info.models != "" {
		fmt.Fprintf(&b, " models=%s", info.models)
	}
	if info.replaced != "" {
		fmt.Fprintf(&b, " replaced=%q", info.replaced)
	}
	fmt.Fprintf(&b, " %d %s %s", sw.status, d.Round(time.Millisecond), size(sw.bytes))
	if info.gone {
		b.WriteString(" client-gone")
	}
	if info.err != nil {
		fmt.Fprintf(&b, " upstream: %v", info.err)
	}
	if info.loraErr != nil {
		fmt.Fprintf(&b, " lora: %q", info.loraErr.Error())
	}
	if info.confErr != nil {
		fmt.Fprintf(&b, " config: %v", info.confErr)
	}
	log.Print(b.String())
}

func size(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1fMB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fKB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%dB", n)
}

// vmNames maps a VM's mpdnet address to mpd-<NNN> from the registry. It
// reloads when an address is unknown or the map is old, at most once a
// second, so a new VM or a changed address shows up without a restart.
type vmNames struct {
	mu     sync.Mutex
	byIP   map[string]string
	loaded time.Time
}

func (v *vmNames) lookup(ip string) string {
	v.mu.Lock()
	defer v.mu.Unlock()
	name, ok := v.byIP[ip]
	age := time.Since(v.loaded)
	if (!ok || age > 30*time.Second) && age > time.Second {
		v.reload()
		name, ok = v.byIP[ip]
	}
	if !ok {
		return ip
	}
	return name
}

func (v *vmNames) reload() {
	v.loaded = time.Now()
	entries, err := registry.List()
	if err != nil {
		return // keep the old map
	}
	v.byIP = make(map[string]string, len(entries))
	for _, e := range entries {
		v.byIP[e.IP] = e.ID.Name()
	}
}

// dumpRequest prints what a VM sent, Authorization redacted, and what
// upstream will see in its place.
func dumpRequest(who string, r *http.Request, body []byte, keyed bool) {
	var b strings.Builder
	fmt.Fprintf(&b, "--- %s request\n%s %s %s\n", who, r.Method, r.URL.RequestURI(), r.Proto)
	writeHeaders(&b, r.Header)
	switch {
	case keyed:
		b.WriteString("(upstream gets: the Mac's key in place of the above Authorization)\n")
	case r.Header.Get("Authorization") == "":
		b.WriteString("(upstream gets: no Authorization)\n")
	default:
		b.WriteString("(upstream gets: the VM's Authorization as is)\n")
	}
	b.WriteString("\n")
	b.Write(body)
	log.Print(b.String())
}

// dumpResponse prints what the VM got back: from upstream, or mpd-llm's
// own refusal.
func dumpResponse(who string, sw *statusWriter) {
	var b strings.Builder
	fmt.Fprintf(&b, "--- %s response %d\n", who, sw.status)
	writeHeaders(&b, sw.Header())
	b.WriteString("\n")
	b.Write(sw.capture.Bytes())
	log.Print(b.String())
}

func writeHeaders(b *strings.Builder, h http.Header) {
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range h[k] {
			if strings.EqualFold(k, "Authorization") || strings.EqualFold(k, "Proxy-Authorization") {
				v = redact(v)
			}
			fmt.Fprintf(b, "%s: %s\n", k, v)
		}
	}
}

// redact keeps the scheme and a hint of the credential's length.
func redact(v string) string {
	scheme, cred, ok := strings.Cut(v, " ")
	if !ok {
		scheme, cred = "", v
	} else {
		scheme += " "
	}
	return fmt.Sprintf("%s<redacted, %d chars>", scheme, len(cred))
}

// statusWriter records the status and body size for the log, and in debug
// mode the body itself. Unwrap keeps http.ResponseController (and so
// flushing) working through it.
type statusWriter struct {
	http.ResponseWriter
	status  int
	bytes   int64
	capture *bytes.Buffer
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.bytes += int64(n)
	if w.capture != nil {
		w.capture.Write(p[:n])
	}
	return n, err
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
