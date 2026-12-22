package diagnosis

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"

	envorcav1 "envorca.dev/envorca/api/gen/go/envorca/v1"
	"envorca.dev/envorca/daemon/internal/health"
	"envorca.dev/envorca/daemon/internal/wsl"
)

// dnsCheckHost is the name resolved to test DNS.
const dnsCheckHost = wsl.DNSCheckHost

// Per-step budgets inside the network probe. A broken resolver inside WSL
// typically hangs until the resolv.conf timeout, so the Linux lookup gets the
// largest share.
const (
	linuxLookupBudget   = 6 * time.Second
	windowsLookupBudget = 3 * time.Second
	resolvConfBudget    = 2 * time.Second
)

// HostResolver resolves a host name on the Windows (daemon) side and returns
// nil when it resolves.
type HostResolver func(ctx context.Context, host string) error

func defaultHostResolver(ctx context.Context, host string) error {
	_, err := net.DefaultResolver.LookupHost(ctx, host)
	return err
}

// networkProbe checks that DNS works inside the default distribution. When it
// does not, it repeats the lookup on Windows to tell the two common cases
// apart: WSL's own DNS is broken (VPN, stale /etc/resolv.conf), or the
// machine has no network at all.
func networkProbe(runner wsl.Runner, resolve HostResolver) health.Probe {
	return func(ctx context.Context) envorcav1.ComponentStatus {
		if !wsl.Available() {
			return envorcav1.ComponentStatus{Status: envorcav1.Status_UNKNOWN, Summary: "WSL not installed; network check skipped"}
		}
		distro, err := wsl.DefaultDistro(ctx, runner)
		if err != nil || distro == "" {
			return envorcav1.ComponentStatus{Status: envorcav1.Status_UNKNOWN, Summary: "no Linux environment; network check skipped"}
		}
		// Running a lookup inside a stopped distribution would boot it.
		if health.IsPassive(ctx) {
			if running, err := wsl.DefaultRunning(ctx, runner); err == nil && !running {
				return health.Skipped()
			}
		}

		lctx, cancel := context.WithTimeout(ctx, linuxLookupBudget)
		linuxErr := wsl.Resolve(lctx, runner, distro, dnsCheckHost)
		timedOut := errors.Is(lctx.Err(), context.DeadlineExceeded)
		cancel()
		if linuxErr == nil {
			return envorcav1.ComponentStatus{Status: envorcav1.Status_HEALTHY, Summary: "DNS works inside " + distro}
		}
		if ctx.Err() != nil {
			return envorcav1.ComponentStatus{Status: envorcav1.Status_UNKNOWN, Summary: "network check interrupted"}
		}

		wctx, cancel := context.WithTimeout(ctx, windowsLookupBudget)
		windowsErr := resolve(wctx, dnsCheckHost)
		cancel()

		if windowsErr != nil {
			return envorcav1.ComponentStatus{
				Status:         envorcav1.Status_WARNING,
				Code:           health.CodeNetworkOffline,
				Summary:        "no DNS on Windows either; the machine appears to be offline",
				Reason:         "Windows itself cannot resolve " + dnsCheckHost + ", so this is not a WSL problem.",
				Recommendation: "Check your internet connection, VPN or proxy, then run `envorca doctor` again.",
			}
		}

		failure := "fails"
		if timedOut {
			failure = "times out"
		}
		reason := "Package managers, git and docker pulls inside WSL cannot reach the internet. " +
			"This is usually caused by a VPN or a stale /etc/resolv.conf"
		if ns := nameserver(ctx, runner, distro); ns != "" {
			reason += " (current nameserver " + ns + ")"
		}
		return envorcav1.ComponentStatus{
			Status:               envorcav1.Status_CRITICAL,
			Code:                 health.CodeWSLDNSFailed,
			SafeToFix:            true,
			RequiresConfirmation: true,
			Summary:              "DNS " + failure + " inside " + distro + " but works on Windows",
			Reason:               reason + ".",
			Recommendation: "Restart WSL (`envorca repair` can do it). If you use a VPN, set `dnsTunneling=true` " +
				"(or `networkingMode=mirrored`) under [wsl2] in %UserProfile%\\.wslconfig, then restart WSL.",
		}
	}
}

// nameserver returns the first nameserver in the distribution's
// /etc/resolv.conf, or "" when it cannot be read.
func nameserver(ctx context.Context, runner wsl.Runner, distro string) string {
	ctx, cancel := context.WithTimeout(ctx, resolvConfBudget)
	defer cancel()
	out, err := runner(ctx, "--distribution", distro, "--", "cat", "/etc/resolv.conf")
	if err != nil {
		return ""
	}
	return parseNameserver(string(out))
}

func parseNameserver(resolvConf string) string {
	for _, line := range strings.Split(resolvConf, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "nameserver" {
			return fields[1]
		}
	}
	return ""
}
