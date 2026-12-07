package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/mutms/mpd-virt/go/internal/gw"
	"github.com/mutms/mpd-virt/go/internal/host"
	"github.com/mutms/mpd-virt/go/internal/paths"
	"github.com/mutms/mpd-virt/go/internal/registry"
	"github.com/mutms/mpd-virt/go/internal/vm"
	"github.com/mutms/mpd-virt/go/internal/vmid"
	"github.com/spf13/cobra"
)

// removeCmd deletes a VM: unregisters it from gw, stops and deletes its
// container, and wipes its host-side state — registry entry, per-VM CA,
// pinned host key. The root CA survives.
//
// Guarded by typing the VM name (or --yes): the VM and everything in it go.
func removeCmd() *cobra.Command {
	var assumeYes bool
	cmd := &cobra.Command{
		Use:     "remove <NNN>",
		Aliases: []string{"delete", "rm"},
		Short:   "Delete a VM and everything mpd-virt holds for it",
		Long: "Unregisters the VM from mpd-gw, stops and deletes its container, and\n" +
			"removes ~/.mpd-virt/<NNN>/ (registry entry, per-VM CA) and the pinned\n" +
			"ssh host key. The root CA survives. A VM created again at the same\n" +
			"number is a clean first contact.\n\n" +
			"Requires typing the VM name (mpd-<NNN>) to confirm, or --yes.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := vmid.Parse(args[0])
			if err != nil {
				return err
			}
			fmt.Printf("remove %s — DELETES the VM and its disk\n", id.Name())
			if !assumeYes && !confirmWord(id.Name()) {
				fmt.Println("aborted — nothing changed")
				return nil
			}

			if err := removeVM(cmd.Context(), cmd.OutOrStdout(), id); err != nil {
				return err
			}
			pass("~/.mpd-virt/" + id.String() + "/ and the pinned host key removed (the root CA survives)")
			fmt.Printf("\n✓ %s removed.\n", id.Name())
			return nil
		},
	}
	cmd.Flags().BoolVar(&assumeYes, "yes", false, "skip the typed confirmation")
	return cmd
}

// removeVM unregisters a VM from gw, stops and deletes its container, and
// removes its pinned host key and registry dir. Shared by remove and
// uninstall.
func removeVM(ctx context.Context, out io.Writer, id vmid.ID) error {
	// Best-effort: gw may be down.
	if err := gw.RemovePeer(ctx, id); err == nil {
		pass("unregistered from " + gw.Name)
	}
	// A running container refuses delete, so stop it first. Before
	// the registry goes, so a failure here leaves a re-runnable state.
	// Unknown means the container CLI could not say: never shut down over
	// ssh what may be no container at all (an old v0.1 record, say).
	st := vm.GetState(ctx, id)
	if st == vm.Unknown {
		return fmt.Errorf("cannot tell whether %s is a container — is `container system start` done?", id.Name())
	}
	if st != vm.Absent {
		var t *host.Target
		if e, err := registry.Load(id); err == nil {
			if tt, err := vmTarget(ctx, id, e.IP); err == nil {
				t = &tt
			}
		}
		vm.Stop(ctx, out, id, t)
		if err := vm.Delete(ctx, out, id); err != nil {
			return err
		}
		pass("VM deleted")
	}
	if err := os.Remove(paths.VSCodeKnownHosts(id)); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(paths.KnownHosts(id)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("pinned host key: %w", err)
	}
	if err := registry.Remove(id); err != nil {
		return fmt.Errorf("registry: %w", err)
	}
	return nil
}

// confirmWord makes the operator type an exact word (the VM name for
// remove, "uninstall" for uninstall, "delete" for clearing a failed
// create's leftovers) to confirm a trust-relevant action.
// Anything else — including EOF on a non-interactive stdin — aborts.
func confirmWord(want string) bool {
	fmt.Printf("Type %s to confirm (anything else aborts): ", want)
	sc := bufio.NewScanner(os.Stdin)
	if !sc.Scan() {
		return false
	}
	return strings.TrimSpace(sc.Text()) == want
}
