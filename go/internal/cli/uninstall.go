package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/mutms/mpd-virt/go/internal/ca"
	"github.com/mutms/mpd-virt/go/internal/paths"
	"github.com/mutms/mpd-virt/go/internal/registry"
	"github.com/mutms/mpd-virt/go/internal/sshconfig"
	"github.com/spf13/cobra"
)

// uninstallCmd removes mpd-virt from this Mac: it deletes every VM (as
// `remove` does) and wipes mpd-virt's own state under ~/.mpd-virt and the
// ssh-config block. Kept: the root CA, so a later install needs no re-trust,
// and the developer's own files (vm.env, config.json, assets/, installers/),
// which mpd-virt never wrote and cannot reproduce. The gateway and the CA's
// Keychain entry are reported, not removed.
//
// Typing "uninstall" is the only confirmation: there is no --yes.
func uninstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall",
		Short: "Remove mpd-virt from this Mac: DELETE every VM + wipe host state (keep the root CA and your own files)",
		Long: "Deletes every VM (as `remove` does), then wipes mpd-virt's state under\n" +
			"~/.mpd-virt/ and the ~/.ssh/config block.\n\n" +
			"Kept: the root CA (~/.mpd-virt/conf/caroot), so a later install needs\n" +
			"no re-trust, and your own vm.env, config.json, assets/ and installers/.\n" +
			"The gateway and Keychain trust are reported as follow-ups.\n" +
			"Requires typing 'uninstall' to confirm.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			entries, err := registry.List()
			if err != nil {
				return err
			}
			fmt.Printf("uninstall mpd-virt — DELETES %d VM and everything in them, then wipes ~/.mpd-virt (keeping the root CA and your own files) and the ssh-config block.\n", len(entries))
			if !confirmWord("uninstall") {
				fmt.Println("aborted — nothing changed")
				return nil
			}

			// 1. Delete every VM. One failure must not strand the rest.
			failed := 0
			for _, e := range entries {
				fmt.Printf("\n▶ %s\n", e.ID.Name())
				if err := removeVM(cmd.Context(), cmd.OutOrStdout(), e.ID); err != nil {
					fmt.Printf("  ⚠ %s: %v\n", e.ID.Name(), err)
					failed++
				}
			}
			if failed > 0 {
				return fmt.Errorf("%d VM could not be deleted — fix and run uninstall again", failed)
			}
			_ = sshconfig.Strip()
			pass(fmt.Sprintf("deleted %d VM; ssh-config block removed", len(entries)))

			// 2. Wipe the rest of mpd-virt's own state.
			if err := wipeHostStateKeepingOwn(); err != nil {
				return err
			}
			pass("wiped " + paths.Root() + " (kept the root CA and your own files)")

			// 3. Follow-ups this tool won't do for you.
			fmt.Print("\nmpd-virt host state removed. Finish up:\n")
			if _, err := os.Stat(ca.RootCertPath()); err == nil {
				fmt.Printf("  • Root CA kept at %s — a later install reuses it\n"+
					"    (no re-trust). Delete it by hand only if you want a fresh CA.\n",
					paths.CARoot())
			}
			reportCATrustStore(cmd.Context())
			fmt.Print("  • the gateway:  container delete --force mpd-gw mpd-dummy\n" +
				"                  container volume delete mpd-gw-state\n" +
				"                  container network delete mpdgw mpdnet\n" +
				"  • the binary:   rm ~/.local/bin/mpd-virt   (or `make uninstall`)\n")
			return nil
		},
	}
}

// wipeHostStateKeepingOwn removes everything under ~/.mpd-virt except the
// root CA (conf/caroot) and the developer's own files. A missing ~/.mpd-virt
// is a no-op.
func wipeHostStateKeepingOwn() error {
	root := paths.Root()
	top, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read %s: %w", root, err)
	}
	confName := filepath.Base(paths.Conf()) // "conf"
	caName := filepath.Base(paths.CARoot()) // "caroot"
	keep := map[string]bool{
		filepath.Base(paths.VMEnv()):      true, // vm.env
		filepath.Base(paths.Config()):     true, // config.json
		filepath.Base(paths.Assets()):     true, // assets/
		filepath.Base(paths.Installers()): true, // installers/
	}
	for _, e := range top {
		if keep[e.Name()] {
			continue
		}
		if e.Name() == confName {
			// Inside conf, drop everything but caroot.
			confEntries, err := os.ReadDir(paths.Conf())
			if err != nil {
				return fmt.Errorf("read %s: %w", paths.Conf(), err)
			}
			for _, ce := range confEntries {
				if ce.Name() == caName {
					continue
				}
				p := filepath.Join(paths.Conf(), ce.Name())
				if err := os.RemoveAll(p); err != nil {
					return fmt.Errorf("remove %s: %w", p, err)
				}
			}
			continue
		}
		p := filepath.Join(root, e.Name())
		if err := os.RemoveAll(p); err != nil {
			return fmt.Errorf("remove %s: %w", p, err)
		}
	}
	return nil
}
