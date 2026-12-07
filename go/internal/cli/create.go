package cli

import (
	"fmt"
	"os"
	"path/filepath"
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
	var image, memory, pubkeyPath string
	var cpus int
	cmd := &cobra.Command{
		Use:   "create <NNN>",
		Short: "Create a VM from the mpd-vm image and set it up",
		Long: "Runs mpd-<NNN> from the mpd-vm image (container/bin/build.sh) on the\n" +
			"mpdnet network, registers it with the gateway container (gateway/bin/start.sh)\n" +
			"and runs `mpd --vm-setup` in it.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := vmid.Parse(args[0])
			if err != nil {
				return err
			}
			if err := clearLeftoverState(id); err != nil {
				return err
			}
			pubkey, err := readPubKey(pubkeyPath)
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
			return setupVM(cmd.Context(), id, ip)
		},
	}
	cmd.Flags().StringVar(&image, "image", vm.DefaultImage, "image to run")
	cmd.Flags().StringVar(&memory, "memory", "12g", "memory")
	cmd.Flags().IntVar(&cpus, "cpus", 8, "virtual CPUs")
	cmd.Flags().StringVar(&pubkeyPath, "pubkey", "", "public key to authorize (default ~/.ssh/id_ed25519.pub, then id_rsa.pub)")
	return cmd
}

// readPubKey loads the public key to seed into the new VM. An explicit --pubkey
// path wins; otherwise it tries the usual ~/.ssh defaults — the key ssh will
// present to the VM when setup connects.
func readPubKey(path string) (string, error) {
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		for _, name := range []string{"id_ed25519.pub", "id_rsa.pub", "id_ecdsa.pub"} {
			p := filepath.Join(home, ".ssh", name)
			if _, err := os.Stat(p); err == nil {
				path = p
				break
			}
		}
		if path == "" {
			return "", fmt.Errorf("no default SSH public key in ~/.ssh — pass one with --pubkey")
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("reading public key %s: %w", path, err)
	}
	key := strings.TrimSpace(string(b))
	if key == "" {
		return "", fmt.Errorf("public key %s is empty", path)
	}
	return key, nil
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
