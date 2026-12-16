// Command mpd-llm forwards HTTP from the mpd VMs to an LLM server on the Mac.
//
// It listens on the Mac's own mpdnet address (10.161.0.1), the one address
// the VMs share a link with, and proxies a short allow-list of endpoints to
// a server that listens on loopback only (mlx-serve on 127.0.0.1:11234 by
// default). When ~/.mpd-virt/llm-token exists, its API key is added here
// in place of whatever Authorization a VM sends, so the key never enters a
// VM; without it, requests pass through as they are. Each request is logged with the VM it came from. It runs in the
// foreground until Ctrl-C.
//
// mpd's firewall in a managed VM lets the VM reach 10.161.0.1:11234 and
// nothing else on the Mac but ssh's replies.
package main

import (
	"bytes"
	"context"
	"encoding/json"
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
	"/health":              http.MethodGet,
	"/v1/models":           http.MethodGet,
	"/v1/chat/completions": http.MethodPost,
	"/v1/completions":      http.MethodPost,
}

// maxBody caps a request body: it is read whole to log the model.
const maxBody = 16 << 20

// mpdnet is where the VMs are; nothing else may use the proxy.
var mpdnet = netip.MustParsePrefix("10.161.0.0/16")

func main() {
	listen := flag.String("listen", "10.161.0.1:11234", "address the VMs connect to")
	upstream := flag.String("upstream", "http://127.0.0.1:11234", "LLM server on the Mac")
	tokenFile := flag.String("token-file", paths.LLMToken(), "file holding the upstream API key (optional unless given)")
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

	if err := run(*listen, *upstream, *tokenFile, tokenRequired); err != nil {
		fmt.Fprintln(os.Stderr, "mpd-llm:", err)
		os.Exit(1)
	}
}

func run(listen, upstream, tokenFile string, tokenRequired bool) error {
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

	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return fmt.Errorf("%w\n(10.161.0.1 exists only while the mpdnet bridge is up: is mpd-gw running?)", err)
	}

	srv := &http.Server{
		Handler:           newServer(target, token, mpdnet),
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
	source netip.Prefix
	names  *vmNames
}

func newServer(target *url.URL, token string, source netip.Prefix) *server {
	return &server{
		proxy:  newProxy(target, token),
		source: source,
		names:  &vmNames{},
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
		},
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
	err    error
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
	info := &reqInfo{}
	who := r.RemoteAddr
	defer func() { logLine(who, r, sw, info, time.Since(start)) }()

	src, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !s.source.Contains(src.Addr().Unmap()) {
		info.deny = true
		http.Error(sw, "mpd-llm: not from an mpd VM", http.StatusForbidden)
		return
	}
	who = s.names.lookup(src.Addr().Unmap().String())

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
		var peek struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		_ = json.Unmarshal(body, &peek) // upstream judges the body; this is for the log
		info.model, info.stream = peek.Model, peek.Stream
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
	fmt.Fprintf(&b, " %d %s %s", sw.status, d.Round(time.Millisecond), size(sw.bytes))
	if info.err != nil {
		fmt.Fprintf(&b, " upstream: %v", info.err)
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

// statusWriter records the status and body size for the log. Unwrap keeps
// http.ResponseController (and so flushing) working through it.
type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.bytes += int64(n)
	return n, err
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
