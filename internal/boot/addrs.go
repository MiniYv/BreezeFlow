package boot

// addrs.go -- every address this panel is reachable at.
//
// A headless server has no desktop to show a URL on, so the startup log has to
// say all of them: the loopback one for local use, every LAN interface for the
// same network, and the public one when the machine actually faces the internet.
// The public probe is best-effort with a short timeout: on an intranet it simply
// stays empty.

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// panelAddrs returns the addresses a panel bound to host:port can be reached at.
// local is always present; lan holds every non-loopback IPv4; public is empty
// unless the lookup succeeds.
func panelAddrs(host string, port int) (local, lan, public string) {
	local = fmt.Sprintf("http://127.0.0.1:%d/", port)

	// A panel bound to loopback has exactly one address.
	if host != "" && host != "0.0.0.0" && host != "::" && !isUnspecified(host) {
		if host == "127.0.0.1" || host == "::1" || host == "localhost" {
			return local, "", ""
		}
		return fmt.Sprintf("http://%s:%d/", host, port), "", ""
	}

	var lans []string
	ifaces, err := net.Interfaces()
	if err == nil {
		for _, ifc := range ifaces {
			if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, aerr := ifc.Addrs()
			if aerr != nil {
				continue
			}
			for _, a := range addrs {
				ipNet, ok := a.(*net.IPNet)
				if !ok || ipNet.IP.To4() == nil || ipNet.IP.IsLoopback() || ipNet.IP.IsLinkLocalUnicast() {
					continue
				}
				lans = append(lans, fmt.Sprintf("http://%s:%d/", ipNet.IP.String(), port))
			}
		}
	}
	if len(lans) > 0 {
		lan = strings.Join(lans, " , ")
	}
	if host == "" || host == "0.0.0.0" || host == "::" || isUnspecified(host) {
		public = probePublicAddr(port)
	}
	return local, lan, public
}

func isUnspecified(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && ip.IsUnspecified()
}

// publicLookups are tried in order. A single service is not enough: some
// networks reject a particular host's certificate while the others answer
// normally, and the probe must not depend on one vendor staying reachable.
var publicLookups = []string{
	"https://icanhazip.com",
	"https://ifconfig.me/ip",
	"https://api.ipify.org",
}

// probePublicAddr asks the lookup services for the egress address. Each gets a
// short budget, failures are skipped, and nothing here blocks startup for long.
func probePublicAddr(port int) string {
	for _, url := range publicLookups {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			cancel()
			continue
		}
		cli := &http.Client{Timeout: 2 * time.Second}
		resp, err := cli.Do(req)
		if err != nil {
			cancel()
			continue
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, 64))
		resp.Body.Close()
		cancel()
		if rerr != nil || resp.StatusCode != http.StatusOK {
			continue
		}
		ip := strings.TrimSpace(string(body))
		if net.ParseIP(ip) == nil {
			continue
		}
		// The address only counts when this host actually holds it. Behind NAT the
		// lookup answers with the provider's egress address, which is not reachable
		// inbound without a port mapping, so printing it would be misleading.
		if !hostOwnsIP(ip) {
			continue
		}
		return fmt.Sprintf("http://%s:%d/", ip, port)
	}
	return ""
}

// hostOwnsIP reports whether ip is configured on one of this machine's
// interfaces, which is what makes an inbound connection possible.
func hostOwnsIP(ip string) bool {
	target := net.ParseIP(ip)
	if target == nil {
		return false
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return false
	}
	for _, ifc := range ifaces {
		addrs, aerr := ifc.Addrs()
		if aerr != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if ok && ipNet.IP.Equal(target) {
				return true
			}
		}
	}
	return false
}

// logPanelAddrs writes one line per reachable address.
func logPanelAddrs(log interface{ Infof(string, ...any) }, host string, port int) {
	local, lan, public := panelAddrs(host, port)
	log.Infof("webui reachable at %s (local)", local)
	if lan != "" {
		log.Infof("webui reachable at %s (lan)", lan)
	}
	if public != "" {
		log.Infof("webui reachable at %s (public)", public)
	}
}