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
	"sort"
	"strings"
	"syscall"

	"github.com/mutms/mpd-virt/gateway/go/internal/banned"
	"github.com/mutms/mpd-virt/gateway/go/internal/dnsnames"
	"github.com/mutms/mpd-virt/gateway/go/internal/mgmt"
	"github.com/mutms/mpd-virt/gateway/go/internal/peers"
	"github.com/mutms/mpd-virt/gateway/go/internal/relay"
	"github.com/mutms/mpd-virt/gateway/go/internal/servers"
	"github.com/mutms/mpd-virt/gateway/go/internal/vmlog"
	"github.com/mutms/mpd-virt/gateway/go/internal/vmstate"
)

var version = "dev"

// macAddr is gw's fixed address on mpdgw, the network the Mac shares.
const macAddr = "10.160.254.1:80"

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
  gw server list
  gw lock NNN              cut VM NNN off: no traffic through gw either way
  gw unlock NNN
  gw proxy NNN             send VM NNN's TCP egress through mpd-proxy
  gw unproxy NNN
  gw status                one line per VM: NNN [peer] [locked] [proxied]
  gw log NNN               VM NNN's event log`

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
		if err := peers.Add(args[2], args[3]); err != nil {
			return err
		}
		logEvent(args[2], "registered")
	case args[0] == "peer" && len(args) == 3 && args[1] == "remove":
		if err := peers.Remove(args[2]); err != nil {
			return err
		}
		if err := vmstate.Clear(args[2]); err != nil {
			return err
		}
		logEvent(args[2], "unregistered")
	case len(args) == 2 && args[0] == "lock":
		return vmstate.Lock(args[1], "by mpd-virt")
	case len(args) == 2 && args[0] == "unlock":
		return vmstate.Unlock(args[1])
	case len(args) == 2 && args[0] == "proxy":
		return vmstate.Proxy(args[1])
	case len(args) == 2 && args[0] == "unproxy":
		return vmstate.Unproxy(args[1])
	case len(args) == 1 && args[0] == "status":
		return status()
	case len(args) == 2 && args[0] == "log":
		if err := peers.CheckID(args[1]); err != nil {
			return err
		}
		out, err := vmlog.Read(args[1])
		if err != nil {
			return err
		}
		fmt.Print(out)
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

// status prints every VM gw knows of, registered or switched.
func status() error {
	ps, err := peers.List()
	if err != nil {
		return err
	}
	flags := map[string][]string{}
	for _, p := range ps {
		flags[p.ID] = append(flags[p.ID], "peer")
	}
	for _, kind := range []string{vmstate.Locked, vmstate.Proxied} {
		for _, id := range vmstate.IDs(kind) {
			flags[id] = append(flags[id], kind)
		}
	}
	ids := make([]string, 0, len(flags))
	for id := range flags {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		fmt.Println(id, strings.Join(flags[id], " "))
	}
	return nil
}

func logEvent(id, msg string) {
	if err := vmlog.Append(id, "%s", msg); err != nil {
		log.Printf("gw: log %s: %v", id, err)
	}
}

func serve() {
	if err := peers.ApplyAll(); err != nil {
		log.Printf("gw: applying peers: %v", err)
	}
	if err := vmstate.ApplyAll(); err != nil {
		log.Printf("gw: applying locks and proxies: %v", err)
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
	go mgmt.Serve(ctx)
	names := dnsnames.New(dnsnames.LogFile)
	if list, err := banned.Load(banned.File); err != nil {
		log.Printf("gw: banned: %v", err)
	} else {
		names.OnQuery = list.Query
	}
	go banned.Serve(ctx)
	go names.Follow(ctx)
	go relay.Serve(ctx, names)
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("gw: %v", err)
		}
	}()
	log.Printf("gw %s listening on %s", version, macAddr)
	<-ctx.Done()
	_ = srv.Shutdown(context.Background())
}
