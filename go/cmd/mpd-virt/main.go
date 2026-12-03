// Command mpd-virt runs mpd VMs as Apple containers on macOS.
//
// It is the host-side counterpart to `mpd`, which runs inside the VM.
// mpd-virt creates the containers behind the mpd-gw gateway, then drives
// them over SSH — it owns nothing inside the VM beyond what SSH and the
// mpd binary already provide.
//
// The grammar is verb-first: `mpd-virt create 160`. Every verb names a VM by its id NNN, from which
// the hostname (mpd-<NNN>) and zone derive; the host IP does not — see
// internal/vmid.
package main

import (
	"fmt"
	"os"

	"github.com/mutms/mpd-virt/go/internal/cli"
)

// version is stamped at build time via -ldflags.
var version = "dev"

func main() {
	if err := cli.Root(version).Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "mpd-virt:", err)
		os.Exit(1)
	}
}
