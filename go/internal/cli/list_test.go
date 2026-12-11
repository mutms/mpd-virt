package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/mutms/mpd-virt/go/internal/gw"
	"github.com/mutms/mpd-virt/go/internal/registry"
	"github.com/mutms/mpd-virt/go/internal/vm"
	"github.com/mutms/mpd-virt/go/internal/vmid"
)

func mustID(t *testing.T, s string) vmid.ID {
	t.Helper()
	id, err := vmid.Parse(s)
	if err != nil {
		t.Fatalf("vmid.Parse(%q): %v", s, err)
	}
	return id
}

func TestStateWord(t *testing.T) {
	for st, want := range map[vm.State]string{
		vm.Running: "up", vm.Stopped: "down", vm.Absent: "missing", vm.Unknown: "?",
	} {
		if got := stateWord(st); got != want {
			t.Errorf("stateWord(%q) = %q, want %q", st, got, want)
		}
	}
}

func TestStates(t *testing.T) {
	orig := vmState
	vmState = func(_ context.Context, id vmid.ID) vm.State {
		if id.String() == "150" {
			return vm.Running
		}
		return vm.Stopped
	}
	t.Cleanup(func() { vmState = orig })
	got := states(context.Background(), []registry.Entry{{ID: mustID(t, "150")}, {ID: mustID(t, "151")}})
	if strings.Join(got, ",") != "up,down" {
		t.Errorf("states = %q", got)
	}
}

func TestStatusText(t *testing.T) {
	for _, tc := range []struct {
		state string
		st    gw.VMState
		want  string
	}{
		{"up", gw.VMState{}, "up"},
		{"up", gw.VMState{Locked: true}, "up [locked]"},
		{"down", gw.VMState{Proxied: true}, "down [proxied]"},
		{"up", gw.VMState{Locked: true, Proxied: true}, "up [locked] [proxied]"},
	} {
		if got := statusText(tc.state, tc.st); got != tc.want {
			t.Errorf("statusText(%q, %+v) = %q, want %q", tc.state, tc.st, got, tc.want)
		}
	}
}

func TestRenderRow(t *testing.T) {
	e := registry.Entry{ID: mustID(t, "150"), IP: "10.161.0.20", Description: "moodle 5.0 plugins"}
	f := rowFormat(len("up [proxied]"))
	if got := renderRow(f, e, "up", gw.VMState{Proxied: true}, false); got != "150  mpd-150  10.161.0.20      up [proxied] moodle 5.0 plugins" {
		t.Errorf("row %q", got)
	}
	if got := renderRow(f, registry.Entry{ID: e.ID, IP: e.IP}, "down", gw.VMState{}, false); got != "150  mpd-150  10.161.0.20      down" {
		t.Errorf("row without description %q", got)
	}
}

// Green only when up and registered with gw; red when locked, whatever
// else; no colour at all when colour is off.
func TestRenderRowColour(t *testing.T) {
	e := registry.Entry{ID: mustID(t, "150"), IP: "10.161.0.20"}
	f := rowFormat(len("STATUS"))
	for _, tc := range []struct {
		state string
		st    gw.VMState
		color bool
		want  string
	}{
		{"up", gw.VMState{Peer: true}, true, ansiGreen},
		{"up", gw.VMState{}, true, ""},
		{"down", gw.VMState{Peer: true}, true, ""},
		{"up", gw.VMState{Peer: true, Locked: true}, true, ansiRed},
		{"down", gw.VMState{Locked: true}, true, ansiRed},
		{"up", gw.VMState{Peer: true, Locked: true}, false, ""},
	} {
		got := renderRow(f, e, tc.state, tc.st, tc.color)
		if tc.want == "" && strings.Contains(got, "\033[") || tc.want != "" && !strings.HasPrefix(got, tc.want) {
			t.Errorf("%s %+v colour=%v: %q", tc.state, tc.st, tc.color, got)
		}
	}
}
