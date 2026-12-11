package cli

import (
	"context"
	"fmt"

	"github.com/mutms/mpd-virt/go/internal/gw"
	"github.com/mutms/mpd-virt/go/internal/vmid"
	"github.com/spf13/cobra"
)

// proxyCmd sends a VM's TCP egress through mpd-proxy (mitmproxy), which is
// optional: nothing else needs it, and this is the only verb that checks it.
func proxyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "proxy <NNN>",
		Short: "Send a VM's outgoing TCP through mpd-proxy (mitmproxy); UDP is dropped",
		Long: "gw relays the VM's outgoing TCP to mpd-proxy, which shows it in mitmweb\n" +
			"at http://" + gw.ProxyAddr + ":8081/. Outgoing UDP other than DNS to gw is\n" +
			"dropped meanwhile, so HTTP/3 falls back to TCP. When mpd-proxy is down the\n" +
			"VM's connections fail rather than go direct. Start it first with\n" +
			"proxy/bin/start.sh.\n\n" +
			"The VM trusts mitmproxy's CA in its system store while proxied\n" +
			"(" + proxyCAPath + "); `unproxy` removes it. Node.js follows through\n" +
			"NODE_EXTRA_CA_CERTS, which the mpd-vm image sets for every ssh login.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gw.CheckProxyRunning(cmd.Context()); err != nil {
				return err
			}
			if err := gwSwitch(gw.Proxy, "proxied — flows at http://"+gw.ProxyAddr+":8081/, `mpd-virt unproxy %s` to undo")(cmd, args); err != nil {
				return err
			}
			id, _ := vmid.Parse(args[0])
			proxyCAForVM(cmd.Context(), id, true)
			return nil
		},
	}
}

func unproxyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "unproxy <NNN>",
		Short: "Send a VM's traffic direct again, and stop trusting mitmproxy's CA",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gwSwitch(gw.Unproxy, "unproxied")(cmd, args); err != nil {
				return err
			}
			id, _ := vmid.Parse(args[0])
			proxyCAForVM(cmd.Context(), id, false)
			return nil
		},
	}
}

// logCmd prints a VM's event log from gw: registration, locks and why,
// proxy changes.
func logCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "log <NNN>",
		Short: "Print a VM's gateway log (registration, locks and why, proxy changes)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return printLog(cmd.Context(), args[0])
		},
	}
}

func printLog(ctx context.Context, arg string) error {
	id, err := vmid.Parse(arg)
	if err != nil {
		return err
	}
	if err := gw.CheckRunning(ctx); err != nil {
		return err
	}
	out, err := gw.Log(ctx, id)
	if err != nil {
		return err
	}
	if out == "" {
		fmt.Printf("no log for %s\n", id.Name())
		return nil
	}
	fmt.Println(out)
	return nil
}
