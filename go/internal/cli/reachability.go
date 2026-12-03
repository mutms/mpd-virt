package cli

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/mutms/mpd-virt/go/internal/backend"
	"github.com/mutms/mpd-virt/go/internal/gw"
	"github.com/mutms/mpd-virt/go/internal/host"
	"github.com/mutms/mpd-virt/go/internal/registry"
	"github.com/mutms/mpd-virt/go/internal/sshconfig"
	"github.com/mutms/mpd-virt/go/internal/vmid"
	"github.com/spf13/cobra"
)

// connectGW (re)registers the VM's wg0 key with the gateway and restarts the
// VM's tunnel, so it handshakes now rather than at the next rekey — after a
// gw restart, say. The key is read off the VM, which only ever sends its
// public half.
func connectGW(ctx context.Context, t host.Target, id vmid.ID) error {
	vmPub, err := t.Line(ctx, "sudo wg show wg0 public-key")
	if err != nil {
		return err
	}
	if err := gw.AddPeer(ctx, id, vmPub); err != nil {
		return err
	}
	if r, err := t.Run(ctx, "sudo systemctl restart wg-quick@wg0"); err != nil {
		return err
	} else if r.Failed() {
		return fmt.Errorf("restarting wg-quick@wg0 on %s failed", id.Name())
	}
	pass("registered with " + gw.Name + ", tunnel restarted")
	return nil
}

// startCmd brings an adopted VM into service and points the Mac at it: power
// it on through its backend, resolve its current IP, wire WireGuard
// reachability, and verify the overlay. It re-resolves by name so a VM that
// moved (a restarted container's new address) is found wherever it is now. This
// is the one command to run after a VM (re)starts or moves — there is no
// separate "sync".
func startCmd() *cobra.Command {
	var username string
	cmd := &cobra.Command{
		Use:   "start <NNN>",
		Short: "Start a VM, re-register it with the gateway, verify",
		Long: "Starts the VM, records the address it came up on, re-registers it with\n" +
			"mpd-gw and restarts its tunnel (run it after restarting the gateway too),\n" +
			"then checks DNS, CA trust and the exttests site through the gateway.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := vmid.Parse(args[0])
			if err != nil {
				return err
			}
			e, err := registry.Load(id)
			if err != nil {
				return fmt.Errorf("%s is not adopted (no registry entry): %w", id.Name(), err)
			}
			if err := gw.CheckRunning(cmd.Context()); err != nil {
				return err
			}
			user := username
			if user == "" {
				user = e.User
			}
			// Bring the VM up and find where it is: the backend powers it on
			// (a no-op for generic/proxmox) and returns the IP it came up on,
			// waiting while it boots. A moved/restarted VM is found wherever it
			// is now — no reachable IP means it did not start.
			ip, err := backend.Start(cmd.Context(), cmd.OutOrStdout(), id, backend.Backend(e.Backend))
			if err != nil {
				return err
			}
			if ip != e.IP {
				fmt.Printf("  %s is at %s now (was %s) — updating registry\n", id.Name(), ip, e.IP)
				if err := registry.Save(registry.Entry{ID: id, IP: ip, User: user, Backend: e.Backend}); err != nil {
					return fmt.Errorf("registry: %w", err)
				}
			}
			// The IP lives in two host-side places; keep the direct-ssh block in
			// step.
			if err := sshconfig.Write(id, ip, user); err != nil {
				return fmt.Errorf("ssh config: %w", err)
			}
			t := vmTarget(id, user, ip)
			// Gate everything on one classified reachability check: a
			// refused host key must stop the verb with the remedy in
			// view, not degrade into a string of push warnings.
			if err := t.CheckReachable(cmd.Context()); err != nil {
				return err
			}
			// Assets are deliberately NOT re-pushed here: they overlay into
			// /opt/mpd/assets at adoption and survive reboots, so the frequent
			// `start` skips the trip — edit-and-repush is `mpd-virt update`.
			// Same loop for the developer's MPD_* defaults, and nothing to
			// republish after it — mpd re-reads the file per command.
			syncEnv(cmd.Context(), t, id.String())
			// And the extra ssh keys the developer authorized in vm.json — a
			// bastion, a second device. e carries them from the Load above.
			syncAuthorizedKeys(cmd.Context(), t, e, id.String())
			// Refresh the cached backend note too, so vm.json stays current
			// without waiting for a `list`.
			syncNotes(cmd.Context(), id, backend.Backend(e.Backend))
			if err := connectGW(cmd.Context(), t, id); err != nil {
				return err
			}
			verifyReachable(cmd.Context(), id)
			checkCATrust(cmd.Context(), id)
			verifyTestSite(cmd.Context(), id)
			return nil
		},
	}
	cmd.Flags().StringVar(&username, "username", "", "dev user on the VM (defaults to the registry entry)")
	return cmd
}

// stopCmd shuts a VM down through its backend. The inverse of start.
func stopCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "stop <NNN>",
		Short: "Shut a VM down and wait until it is off",
		Long: "Shuts the VM down cleanly from inside the guest (sudo systemctl\n" +
			"poweroff) and waits until it is off, so an immediate `start` won't\n" +
			"collide with a VM still shutting down. Ctrl-C skips the wait.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := vmid.Parse(args[0])
			if err != nil {
				return err
			}
			e, err := registry.Load(id)
			if err != nil {
				return fmt.Errorf("%s is not adopted (no registry entry): %w", id.Name(), err)
			}
			// Shut the VM down and wait until it is off. It stays registered
			// with gw, which is configuration, not liveness.
			return backend.Stop(cmd.Context(), cmd.OutOrStdout(), id, backend.Backend(e.Backend))
		},
	}
	return cmd
}

// verifyReachable confirms the overlay actually works after wiring it, by
// asking the VM's own dnsmasq (10.163.<NNN>.1:53, reachable only through the
// tunnel) to resolve the VM's zone. Success proves both that the WireGuard
// path routes and that the in-VM resolver answers. It is a health check, not a
// gate: a failure warns rather than fails start, since the peer is registered
// regardless and a fresh tunnel can take a moment to settle (hence the retry).
func verifyReachable(ctx context.Context, id vmid.ID) {
	gateway := fmt.Sprintf("10.163.%d.1", int(id))
	r := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			d := net.Dialer{Timeout: 3 * time.Second}
			return d.DialContext(ctx, network, net.JoinHostPort(gateway, "53"))
		},
	}
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Second)
		}
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		addrs, err := r.LookupHost(c, id.Zone())
		cancel()
		if err == nil {
			for _, a := range addrs {
				if a == gateway {
					pass("overlay verified: " + id.Zone() + " → " + gateway + " (routing + DNS through the tunnel)")
					return
				}
			}
		}
	}
	fmt.Printf("  ⚠ overlay check: could not resolve %s → %s through the tunnel yet.\n"+
		"    Give it a moment and retry, or check the Mac route to 10.163.0.0/16, mpd-gw and wg0 on the VM.\n", id.Zone(), gateway)
}
