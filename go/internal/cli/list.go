package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/mutms/mpd-virt/go/internal/gw"
	"github.com/mutms/mpd-virt/go/internal/registry"
	"github.com/mutms/mpd-virt/go/internal/vm"
	"github.com/spf13/cobra"
)

// listCmd prints one row per VM from the registry, with a live SSH
// reachability probe. The probe is best-effort — a down VM shows "down", it
// does not fail the listing.
func listCmd() *cobra.Command {
	var jsonOut bool
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List VMs (with a live SSH reachability probe)",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			entries, err := registry.List()
			if err != nil {
				return err
			}
			if len(entries) == 0 {
				fmt.Fprintln(os.Stderr, "no VMs — create one with `mpd-virt create <NNN>`.")
				return nil
			}
			if jsonOut {
				return printListJSON(cmd.Context(), entries)
			}
			printListTable(cmd.Context(), entries)
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "output JSON instead of a table")
	return cmd
}

const listRow = "%-4s %-8s %-16s %-8s %s\n"

// probeRows resolves every entry's SSH column concurrently, aligned to
// entries by index, so the listing is only as slow as the slowest VM.
func probeRows(ctx context.Context, entries []registry.Entry) []string {
	rows := make([]string, len(entries))
	var wg sync.WaitGroup
	for i, e := range entries {
		wg.Add(1)
		go func(i int, e registry.Entry) {
			defer wg.Done()
			rows[i] = entryState(ctx, e)
		}(i, e)
	}
	wg.Wait()
	return rows
}

// entryState is the SSH column for one VM: the container's state when it is
// not running, otherwise a live SSH dial — running is not reachable (it may
// still be booting).
func entryState(ctx context.Context, e registry.Entry) string {
	switch st := vmState(ctx, e.ID); st {
	case vm.Stopped, vm.Absent:
		return string(st)
	}
	return sshState(ctx, e.IP)
}

// vmState is the container state probe as a var, so tests can substitute it.
var vmState = vm.GetState

// ANSI green for a row whose VM is registered with gw, red for a locked
// one, and the reset that ends either. Foreground only, so the padding
// spaces stay invisible.
const (
	ansiGreen = "\033[32m"
	ansiRed   = "\033[31m"
	ansiReset = "\033[0m"
)

// gwStatus is what gw knows of each VM, one query for the whole listing.
// A var so tests can substitute it.
var gwStatus = func() map[string]gw.VMState {
	return gw.Status(context.Background())
}

// sshLocked replaces the SSH column of a locked VM: its network is cut at
// gw, whatever the probe says (ssh from the Mac still works).
const sshLocked = "locked"

// colorEnabled reports whether to emit ANSI colour: stdout is a real terminal
// and NO_COLOR is unset (https://no-color.org). A var so a test can force it;
// piping `ls` to a file or another program gets clean, uncoloured text.
var colorEnabled = func() bool {
	if _, ok := os.LookupEnv("NO_COLOR"); ok {
		return false
	}
	fi, err := os.Stdout.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// headerLine is the table header, printed before the probes so the table's
// shape appears immediately rather than after the slowest dial.
func headerLine() string {
	return fmt.Sprintf(listRow, "NNN", "NAME", "IP", "SSH", "DESCRIPTION")
}

// renderRow formats one VM's row. A locked VM reads "locked" in the SSH
// column and is painted red; otherwise the row is green only when the VM is
// both reachable (SSH up) and registered with gw — the VMs whose sites work.
// A proxied VM says so before its description.
func renderRow(e registry.Entry, ssh string, st gw.VMState, color bool) string {
	desc := e.Description
	if st.Proxied {
		desc = strings.TrimSpace("[proxied] " + desc)
	}
	if st.Locked {
		ssh = sshLocked
	}
	row := strings.TrimRight(fmt.Sprintf(listRow, e.ID.String(), e.ID.Name(), e.IP, ssh, desc), " \n") + "\n"
	switch {
	case color && st.Locked:
		return ansiRed + strings.TrimSuffix(row, "\n") + ansiReset + "\n"
	case color && st.Peer && ssh == sshUp:
		return ansiGreen + strings.TrimSuffix(row, "\n") + ansiReset + "\n"
	}
	return row
}

func printListTable(ctx context.Context, entries []registry.Entry) {
	fmt.Print(headerLine())
	probes := probeRows(ctx, entries)
	status := gwStatus()
	color := colorEnabled()
	for i, e := range entries {
		fmt.Print(renderRow(e, probes[i], status[e.ID.String()], color))
	}
}

func printListJSON(ctx context.Context, entries []registry.Entry) error {
	probes := probeRows(ctx, entries)
	status := gwStatus()
	type row struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		IP          string `json:"ip"`
		SSH         string `json:"ssh"`
		GW          bool   `json:"gw"`
		Locked      bool   `json:"locked"`
		Proxied     bool   `json:"proxied"`
		Description string `json:"description"`
	}
	rows := make([]row, 0, len(entries))
	for i, e := range entries {
		st := status[e.ID.String()]
		rows = append(rows, row{e.ID.String(), e.ID.Name(), e.IP, probes[i], st.Peer, st.Locked, st.Proxied, e.Description})
	}
	b, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}

// sshState reports whether the VM answers on ssh, as a quick liveness signal.
// A short timeout keeps a down VM from stalling the whole listing.
func sshState(ctx context.Context, ip string) string {
	if ip == "" {
		return "?"
	}
	d := net.Dialer{Timeout: 2 * time.Second}
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ip, "22"))
	if err != nil {
		return "down"
	}
	_ = c.Close()
	return sshUp
}

// sshUp is the SSH column's one "reachable now" value — the dial answered.
// Every other value (down, ?, stopped, absent) means not reachable,
// and only a reachable VM earns the green highlight.
const sshUp = "up"
