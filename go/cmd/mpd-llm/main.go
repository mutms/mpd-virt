// Command mpd-llm forwards HTTP from the mpd VMs to an LLM server on the Mac.
//
// It listens on the Mac's own mpdnet address (10.161.0.1), the one address
// the VMs share a link with, and proxies every request to a server that
// listens on loopback only (mlx-serve on 127.0.0.1:11234 by default). It
// runs in the foreground until Ctrl-C.
//
// Nothing is filtered yet: every method and path is forwarded.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// version is stamped at build time via -ldflags.
var version = "dev"

func main() {
	listen := flag.String("listen", "10.161.0.1:11234", "address the VMs connect to")
	upstream := flag.String("upstream", "http://127.0.0.1:11234", "LLM server on the Mac")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("mpd-llm", version)
		return
	}
	if err := run(*listen, *upstream); err != nil {
		fmt.Fprintln(os.Stderr, "mpd-llm:", err)
		os.Exit(1)
	}
}

func run(listen, upstream string) error {
	target, err := url.Parse(upstream)
	if err != nil || target.Scheme == "" || target.Host == "" {
		return fmt.Errorf("bad --upstream %q", upstream)
	}

	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return fmt.Errorf("%w\n(10.161.0.1 exists only while the mpdnet bridge is up: is mpd-gw running?)", err)
	}

	srv := &http.Server{
		Handler:           logRequests(newProxy(target)),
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

func newProxy(target *url.URL) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target) // also sets Host to the upstream's
			r.SetXForwarded()
		},
		// Flush every write: completions stream as server-sent events.
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("upstream: %v", err)
			http.Error(w, "mpd-llm: upstream unavailable", http.StatusBadGateway)
		},
	}
}

// statusWriter records the status for the log. Unwrap keeps
// http.ResponseController (and so flushing) working through it.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		log.Printf("%s %s %s %d %s", r.RemoteAddr, r.Method, r.URL.Path, sw.status, time.Since(start).Round(time.Millisecond))
	})
}
