package cli

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/mutms/mpd-virt/go/internal/backend"
	"github.com/mutms/mpd-virt/go/internal/backends"
	"github.com/mutms/mpd-virt/go/internal/gw"
	"github.com/mutms/mpd-virt/go/internal/registry"
	"github.com/mutms/mpd-virt/go/internal/sshconfig"
	"github.com/mutms/mpd-virt/go/internal/vmid"
	"github.com/spf13/cobra"
)

// removeCmd deletes a VM: unregisters it from gw, stops and deletes its
// container, and wipes its host-side state — ssh-config block, registry
// entry, pinned host key, per-VM CA. The root CA survives.
//
// Guarded by typing the VM name (or --yes): the VM and everything in it go.
func removeCmd() *cobra.Command {
	var assumeYes bool
	cmd := &cobra.Command{
		Use:     "remove <NNN>",
		Aliases: []string{"delete", "rm"},
		Short:   "Delete a VM and everything mpd-virt holds for it",
		Long: "Unregisters the VM from mpd-gw, stops and deletes its container, strips\n" +
			"its ~/.ssh/config block and removes ~/.mpd-virt/<NNN>/ (registry entry,\n" +
			"pinned ssh host key, per-VM CA). The root CA survives. A VM created\n" +
			"again at the same number is a clean first contact.\n\n" +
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

			// Best-effort: gw may be down.
			if err := gw.RemovePeer(cmd.Context(), id); err == nil {
				pass("unregistered from " + gw.Name)
			}
			// A running container refuses delete, so stop it first. Before
			// the registry goes, so a failure here leaves a re-runnable state.
			if backend.PowerState(cmd.Context(), id, backends.Container) != string(backend.StateAbsent) {
				if err := backend.Stop(cmd.Context(), cmd.OutOrStdout(), id, backends.Container); err != nil {
					fmt.Printf("  ⚠ could not stop %s: %v (continuing)\n", id.Name(), err)
				}
				if err := backend.Delete(cmd.Context(), cmd.OutOrStdout(), id, backends.Container); err != nil {
					return err
				}
				pass("VM deleted")
			}
			if err := sshconfig.Strip(id); err != nil {
				return fmt.Errorf("ssh config: %w", err)
			}
			pass("~/.ssh/config block removed")
			if err := registry.Remove(id); err != nil {
				return fmt.Errorf("registry: %w", err)
			}
			pass("~/.mpd-virt/" + id.String() + "/ removed (registry, pinned host key, per-VM CA; the root CA survives)")
			fmt.Printf("\n✓ %s removed.\n", id.Name())
			return nil
		},
	}
	cmd.Flags().BoolVar(&assumeYes, "yes", false, "skip the typed confirmation")
	return cmd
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
