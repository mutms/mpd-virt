package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/mutms/mpd-virt/go/internal/gw"
	"github.com/mutms/mpd-virt/go/internal/vmid"
	"github.com/spf13/cobra"
)

// lockCmd cuts a VM off at gw: no traffic through the tunnel in either
// direction — internet, LAN, DNS, project URLs from the Mac. The VM keeps
// running and ssh from the Mac still reaches it, for a look inside.
func lockCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "lock <NNN>",
		Short: "Cut a VM off at the gateway, in and out (ssh from the Mac still works)",
		Long: "Cuts every connection through mpd-gw to and from the VM: internet, LAN,\n" +
			"DNS and its project URLs. The VM keeps running and `ssh mpd-<NNN>` still\n" +
			"works. A lock survives gateway restarts; `start` and `update` refuse a\n" +
			"locked VM. `mpd-virt log <NNN>` shows who locked it and why.",
		Args: cobra.ExactArgs(1),
		RunE: gwSwitch(gw.Lock, "locked — `mpd-virt unlock %s` to undo"),
	}
}

func unlockCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "unlock <NNN>",
		Short: "Lift a VM's lock",
		Args:  cobra.ExactArgs(1),
		RunE:  gwSwitch(gw.Unlock, "unlocked"),
	}
}

// gwSwitch is the shape of lock/unlock/proxy/unproxy: parse the id, make
// sure gw runs, flip the switch, say so.
func gwSwitch(do func(context.Context, vmid.ID) error, done string) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		id, err := vmid.Parse(args[0])
		if err != nil {
			return err
		}
		if err := gw.CheckRunning(cmd.Context()); err != nil {
			return err
		}
		if err := do(cmd.Context(), id); err != nil {
			return err
		}
		pass(id.Name() + " " + strings.ReplaceAll(done, "%s", id.String()))
		return nil
	}
}

// refuseLocked stops a verb that would bring a locked VM's network back.
// When gw cannot be asked, the verb's own gw check reports that.
func refuseLocked(ctx context.Context, id vmid.ID) error {
	if gw.Status(ctx)[id.String()].Locked {
		return fmt.Errorf("%s is locked — see `mpd-virt log %s`, then `mpd-virt unlock %s`", id.Name(), id.String(), id.String())
	}
	return nil
}
