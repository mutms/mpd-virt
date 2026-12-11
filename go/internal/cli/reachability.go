package cli

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/mutms/mpd-virt/go/internal/gw"
	"github.com/mutms/mpd-virt/go/internal/host"
	"github.com/mutms/mpd-virt/go/internal/registry"
	"github.com/mutms/mpd-virt/go/internal/sshconfig"
	"github.com/mutms/mpd-virt/go/internal/vm"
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

// startCmd starts a VM (or finds it running), records its address,
// refreshes what the Mac pushes on every start, reconnects it to the gateway
// and checks the result. Also the way to reconnect after a gateway restart.
func startCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "start <NNN>",
		Short: "Start a VM, re-register it with the gateway, verify",
		Long: "Starts the VM, records the address it came up on, re-registers it with\n" +
			"mpd-gw and restarts its tunnel (run it after restarting the gateway too),\n" +
			"then checks DNS, CA trust and the exttests site through the gateway.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			id, err := vmid.Parse(args[0])
			if err != nil {
				return err
			}
			e, err := registry.Load(id)
			if err != nil {
				return err
			}
			if err := gw.CheckRunning(ctx); err != nil {
				return err
			}
			if err := refuseLocked(ctx, id); err != nil {
				return err
			}
			ip, err := vm.Start(ctx, cmd.OutOrStdout(), id)
			if err != nil {
				return err
			}
			if ip != e.IP {
				fmt.Printf("  %s is at %s now (was %s) — updating registry\n", id.Name(), ip, e.IP)
				if err := registry.Save(registry.Entry{ID: id, IP: ip}); err != nil {
					return fmt.Errorf("registry: %w", err)
				}
			}
			// Adds a block only when its Host line is missing.
			if err := sshconfig.Write(); err != nil {
				return fmt.Errorf("ssh config: %w", err)
			}
			t, err := vmTarget(ctx, id, ip)
			if err != nil {
				return err
			}
			// One classified check first: a refused host key stops the verb
			// with the remedy in view.
			if err := t.CheckReachable(ctx); err != nil {
				return err
			}
			setupVSCode(id)
			// Assets and installers survive reboots in /opt/mpd and are
			// pushed by create and update; env and keys are cheap.
			syncEnv(ctx, t, id.String())
			syncAuthorizedKeys(ctx, t, e, id.String())
			proxyCAOnStart(ctx, t, id)
			if err := connectGW(ctx, t, id); err != nil {
				return err
			}
			verifyReachable(ctx, id)
			checkCATrust(ctx, id)
			verifyTestSite(ctx, id)
			verifyDNSName(ctx, id, ip)
			return nil
		},
	}
}

// stopCmd shuts a VM down and waits until it is off.
func stopCmd() *cobra.Command {
	return &cobra.Command{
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
				return err
			}
			// Without the key, Stop falls back to stopping the container.
			var tp *host.Target
			if t, err := vmTarget(cmd.Context(), id, e.IP); err == nil {
				tp = &t
			}
			vm.Stop(cmd.Context(), cmd.OutOrStdout(), id, tp)
			return nil
		},
	}
}

// verifyReachable confirms the tunnel actually works after wiring it, by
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
					pass("tunnel verified: " + id.Zone() + " → " + gateway + " (routing + DNS through the tunnel)")
					return
				}
			}
		}
	}
	fmt.Printf("  ⚠ tunnel check: could not resolve %s → %s through the tunnel yet.\n"+
		"    Give it a moment and retry, or check the Mac route to 10.163.0.0/16, mpd-gw and wg0 on the VM.\n", id.Zone(), gateway)
}

// verifyDNSName checks that the Mac resolves mpd-<NNN>.mpdvm.test to the
// VM's address, the name `ssh mpd-<NNN>` uses. A warning, not a failure.
// A VM gets a new address on every start, and Apple's container DNS
// answers for it only some seconds later (the Mac may cache the old one
// meanwhile), so it retries for about 20 seconds before warning.
func verifyDNSName(ctx context.Context, id vmid.ID, ip string) {
	var last []string
	for attempt := 0; attempt < 20; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Second)
		}
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		addrs, err := net.DefaultResolver.LookupHost(c, id.DNSName())
		cancel()
		if err != nil {
			last = nil
			continue
		}
		last = addrs
		for _, a := range addrs {
			if a == ip {
				pass("ssh name: " + id.DNSName() + " → " + ip)
				return
			}
		}
	}
	if len(last) > 0 {
		fmt.Printf("  ⚠ ssh name: %s still resolves to %s, not %s (cached); `ssh %s` works once that expires.\n",
			id.DNSName(), strings.Join(last, ", "), ip, id.Name())
		return
	}
	fmt.Printf("  ⚠ ssh name: %s does not resolve to %s, so `ssh %s` fails.\n"+
		"    Set up the %s container DNS domain as gateway/bin/start.sh prints.\n"+
		"    A VM created before that has no name: remove and create it again.\n",
		id.DNSName(), ip, id.Name(), vmid.DNSDomain)
}
