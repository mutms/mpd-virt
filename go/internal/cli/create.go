package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/mutms/mpd-virt/go/internal/ca"
	"github.com/mutms/mpd-virt/go/internal/paths"
	"github.com/mutms/mpd-virt/go/internal/sshconfig"
	"github.com/mutms/mpd-virt/go/internal/vm"
	"github.com/mutms/mpd-virt/go/internal/vmid"
	"github.com/spf13/cobra"
)

// createCmd runs a fresh VM from the mpd-vm image on mpdnet, registers it with
// the gateway, and sets it up over SSH.
func createCmd() *cobra.Command {
	var image, memory string
	var cpus int
	cmd := &cobra.Command{
		Use:   "create <NNN> [description]",
		Short: "Create a VM from the mpd-vm image and set it up",
		Long: "Runs mpd-<NNN> from the mpd-vm image (container/bin/build.sh) on the\n" +
			"mpdnet network, registers it with the gateway container (gateway/bin/start.sh)\n" +
			"and runs `mpd --vm-setup` in it. The description is a short note for\n" +
			"`mpd-virt list`; change it later in ~/.mpd-virt/<NNN>/vm.json.",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := vmid.Parse(args[0])
			if err != nil {
				return err
			}
			if err := clearLeftoverState(id); err != nil {
				return err
			}
			pubkey, err := mpdPubKey()
			if err != nil {
				return err
			}
			// The CAs first: an unusable root stops create before any
			// container exists.
			if err := ca.LoadOrGenerateVM(id); err != nil {
				return err
			}
			// The blocks are static: add them first, so `ssh mpd-<NNN>`
			// works even when a later step fails.
			if err := sshconfig.Write(); err != nil {
				return fmt.Errorf("ssh config: %w", err)
			}
			ip, err := vm.Create(cmd.Context(), cmd.OutOrStdout(), id, vm.CreateOpts{
				Image: image, Memory: memory, CPUs: cpus, User: devUser(), PubKey: pubkey,
			})
			if err != nil {
				return err
			}
			fmt.Printf("created %s → %s\n", id.Name(), ip)
			desc := ""
			if len(args) == 2 {
				desc = strings.TrimSpace(args[1])
			}
			return setupVM(cmd.Context(), id, ip, desc)
		},
	}
	cmd.Flags().StringVar(&image, "image", vm.DefaultImage, "image to run")
	cmd.Flags().StringVar(&memory, "memory", "12g", "memory")
	cmd.Flags().IntVar(&cpus, "cpus", 8, "virtual CPUs")
	return cmd
}

// clearLeftoverState handles host-side state already there for the number.
// A registry entry means a VM — stop. Anything else is left by an unfinished
// create (its per-VM CA, a host key pin) and belongs to no VM: delete it.
func clearLeftoverState(id vmid.ID) error {
	if _, err := os.Stat(paths.VMRecord(id)); err == nil {
		return fmt.Errorf(`%s already exists (registry entry at %s).

    mpd-virt remove %s

then create again.`, id.Name(), paths.VMRecord(id), id.String())
	}
	if err := os.RemoveAll(paths.VMDir(id)); err != nil {
		return err
	}
	if err := os.Remove(paths.VSCodeKnownHosts(id)); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(paths.KnownHosts(id)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
