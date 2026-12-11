package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/mutms/mpd-virt/go/internal/gw"
	"github.com/mutms/mpd-virt/go/internal/registry"
	"github.com/mutms/mpd-virt/go/internal/vm"
	"github.com/spf13/cobra"
)

// listCmd prints one row per VM from the registry: the container's state
// (Apple's runtime knows whether it lives) and what gw holds for it.
func listCmd() *cobra.Command {
	var jsonOut bool
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List VMs with their state",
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

// The STATUS column's state words.
const (
	statusUp      = "up"
	statusDown    = "down"
	statusMissing = "missing"
	statusUnknown = "?"
)

// states asks the runtime for every entry's state concurrently, aligned to
// entries by index.
func states(ctx context.Context, entries []registry.Entry) []string {
	out := make([]string, len(entries))
	var wg sync.WaitGroup
	for i, e := range entries {
		wg.Add(1)
		go func(i int, e registry.Entry) {
			defer wg.Done()
			out[i] = stateWord(vmState(ctx, e.ID))
		}(i, e)
	}
	wg.Wait()
	return out
}

// stateWord is the STATUS word for a container state.
func stateWord(st vm.State) string {
	switch st {
	case vm.Running:
		return statusUp
	case vm.Stopped:
		return statusDown
	case vm.Absent:
		return statusMissing
	}
	return statusUnknown
}

// vmState is the container state probe as a var, so tests can substitute it.
var vmState = vm.GetState

// ANSI green for a VM that is up and registered with gw, red for a locked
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

// statusText is the STATUS column: the state word, then [locked] and
// [proxied] when gw holds the VM so.
func statusText(state string, st gw.VMState) string {
	s := state
	if st.Locked {
		s += " [locked]"
	}
	if st.Proxied {
		s += " [proxied]"
	}
	return s
}

// rowFormat is the table's row layout, STATUS as wide as its widest entry.
func rowFormat(statusWidth int) string {
	return "%-4s %-8s %-16s %-" + strconv.Itoa(statusWidth) + "s %s"
}

// renderRow formats one VM's row (no newline). A locked VM is painted red;
// one that is up and registered with gw (its sites work) green.
func renderRow(format string, e registry.Entry, state string, st gw.VMState, color bool) string {
	row := strings.TrimRight(fmt.Sprintf(format, e.ID.String(), e.ID.Name(), e.IP, statusText(state, st), e.Description), " ")
	switch {
	case color && st.Locked:
		return ansiRed + row + ansiReset
	case color && st.Peer && state == statusUp:
		return ansiGreen + row + ansiReset
	}
	return row
}

func printListTable(ctx context.Context, entries []registry.Entry) {
	words := states(ctx, entries)
	status := gwStatus()
	width := len("STATUS")
	for i, e := range entries {
		width = max(width, len(statusText(words[i], status[e.ID.String()])))
	}
	format := rowFormat(width)
	fmt.Println(strings.TrimRight(fmt.Sprintf(format, "NNN", "NAME", "IP", "STATUS", "DESCRIPTION"), " "))
	color := colorEnabled()
	for i, e := range entries {
		fmt.Println(renderRow(format, e, words[i], status[e.ID.String()], color))
	}
}

func printListJSON(ctx context.Context, entries []registry.Entry) error {
	words := states(ctx, entries)
	status := gwStatus()
	type row struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		IP          string `json:"ip"`
		Status      string `json:"status"`
		GW          bool   `json:"gw"`
		Locked      bool   `json:"locked"`
		Proxied     bool   `json:"proxied"`
		Description string `json:"description"`
	}
	rows := make([]row, 0, len(entries))
	for i, e := range entries {
		st := status[e.ID.String()]
		rows = append(rows, row{e.ID.String(), e.ID.Name(), e.IP, words[i], st.Peer, st.Locked, st.Proxied, e.Description})
	}
	b, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}
