// gw is the mpd gateway, PID 1 of the mpd-gw container after gw-init has set
// up networking. Run with no arguments it applies the registered peers and
// serves; the other commands are run by mpd-virt through `container exec`.
package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"

	"github.com/mutms/mpd-virt/gateway/go/internal/peers"
	"github.com/mutms/mpd-virt/gateway/go/internal/servers"
)

var version = "dev"

// macAddr is gw's fixed address on mpdgw, the network the Mac shares.
const macAddr = "10.162.1.254:80"

const keyFile = "/var/lib/gw/wg.key"

const usage = `usage:
  gw                       apply peers and serve (the container's PID 1)
  gw version
  gw pubkey                gw's WireGuard public key
  gw peer add NNN PUBKEY   register VM NNN
  gw peer remove NNN
  gw peer list
  gw server add NAME IP    answer NAME (under mpd.test) with IP, e.g. a LAN git server
  gw server remove NAME
  gw server list`

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		serve()
		return
	}
	if err := command(args); err != nil {
		fmt.Fprintln(os.Stderr, "gw:", err)
		os.Exit(1)
	}
}

func command(args []string) error {
	switch {
	case args[0] == "version":
		fmt.Println("gw", version)
	case args[0] == "pubkey":
		key, err := os.Open(keyFile)
		if err != nil {
			return err
		}
		defer key.Close()
		cmd := exec.Command("wg", "pubkey")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = key, os.Stdout, os.Stderr
		return cmd.Run()
	case args[0] == "peer" && len(args) == 4 && args[1] == "add":
		return peers.Add(args[2], args[3])
	case args[0] == "peer" && len(args) == 3 && args[1] == "remove":
		return peers.Remove(args[2])
	case args[0] == "peer" && len(args) == 2 && args[1] == "list":
		ps, err := peers.List()
		if err != nil {
			return err
		}
		for _, p := range ps {
			fmt.Println(p.ID, p.Key)
		}
	case args[0] == "server" && len(args) == 4 && args[1] == "add":
		return servers.Add(args[2], args[3])
	case args[0] == "server" && len(args) == 3 && args[1] == "remove":
		return servers.Remove(args[2])
	case args[0] == "server" && len(args) == 2 && args[1] == "list":
		ss, err := servers.List()
		if err != nil {
			return err
		}
		for _, s := range ss {
			fmt.Println(s.Name, s.IP)
		}
	default:
		return fmt.Errorf("unknown command %q\n%s", strings.Join(args, " "), usage)
	}
	return nil
}

func serve() {
	if err := peers.ApplyAll(); err != nil {
		log.Printf("gw: applying peers: %v", err)
	}
	if err := servers.Apply(); err != nil {
		log.Printf("gw: applying servers: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, "mpd gateway %s\n", version)
	})
	srv := &http.Server{Addr: macAddr, Handler: mux}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("gw: %v", err)
		}
	}()
	log.Printf("gw %s listening on %s", version, macAddr)
	<-ctx.Done()
	_ = srv.Shutdown(context.Background())
}
