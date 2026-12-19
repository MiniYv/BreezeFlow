package boot

import (
	"fmt"
	"net/netip"
	"strings"
)

// ListenEndpoint describes one configured TCP listener binding.
type ListenEndpoint struct {
	Name    string
	Host    string
	Port    int
	Enabled bool
}

// PortConflict describes two enabled listeners whose host:port bindings overlap.
type PortConflict struct {
	A    ListenEndpoint
	B    ListenEndpoint
	Port int
}

func (c PortConflict) String() string {
	return fmt.Sprintf("port %d conflict between %s (%s) and %s (%s)",
		c.Port, c.A.Name, c.A.Host, c.B.Name, c.B.Host)
}

type normalizedBind struct {
	norm     string
	family   string // "v4", "v6", "any"
	wildcard bool
}

func normalizeBindHost(host string) normalizedBind {
	h := strings.TrimSpace(strings.ToLower(host))
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	if idx := strings.IndexByte(h, '%'); idx >= 0 {
		h = h[:idx]
	}
	switch h {
	case "", "0.0.0.0":
		return normalizedBind{norm: "0.0.0.0", family: "v4", wildcard: true}
	case "::", "0:0:0:0:0:0:0:0":
		return normalizedBind{norm: "::", family: "any", wildcard: true}
	case "localhost":
		return normalizedBind{norm: "127.0.0.1", family: "v4", wildcard: false}
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		if ip.IsUnspecified() {
			if ip.Is6() {
				return normalizedBind{norm: "::", family: "any", wildcard: true}
			}
			return normalizedBind{norm: "0.0.0.0", family: "v4", wildcard: true}
		}
		if ip.Is4In6() {
			v4 := ip.Unmap()
			if v4.IsUnspecified() {
				return normalizedBind{norm: "0.0.0.0", family: "v4", wildcard: true}
			}
			return normalizedBind{norm: v4.String(), family: "v4", wildcard: false}
		}
		if ip.Is6() {
			return normalizedBind{norm: ip.String(), family: "v6", wildcard: false}
		}
		return normalizedBind{norm: ip.String(), family: "v4", wildcard: false}
	}
	if strings.Contains(h, ":") {
		return normalizedBind{norm: h, family: "v6", wildcard: false}
	}
	return normalizedBind{norm: h, family: "v4", wildcard: false}
}

func bindHostsConflict(a, b normalizedBind) bool {
	if a.norm == b.norm {
		return true
	}
	if a.family == "any" || b.family == "any" {
		return true
	}
	if a.wildcard && (b.family == a.family || b.wildcard) {
		return true
	}
	if b.wildcard && (a.family == b.family || a.wildcard) {
		return true
	}
	return false
}

// DetectPortConflicts reports every pair of enabled endpoints with port > 0
// whose normalized bind addresses overlap on the same port.
func DetectPortConflicts(endpoints []ListenEndpoint) []PortConflict {
	type active struct {
		ep   ListenEndpoint
		bind normalizedBind
	}
	byPort := make(map[int][]active)
	var order []int
	for _, ep := range endpoints {
		if !ep.Enabled || ep.Port <= 0 {
			continue
		}
		if _, exists := byPort[ep.Port]; !exists {
			order = append(order, ep.Port)
		}
		byPort[ep.Port] = append(byPort[ep.Port], active{
			ep:   ep,
			bind: normalizeBindHost(ep.Host),
		})
	}

	var conflicts []PortConflict
	for _, port := range order {
		list := byPort[port]
		for i := 0; i < len(list); i++ {
			for j := i + 1; j < len(list); j++ {
				if bindHostsConflict(list[i].bind, list[j].bind) {
					conflicts = append(conflicts, PortConflict{
						A:    list[i].ep,
						B:    list[j].ep,
						Port: port,
					})
				}
			}
		}
	}
	return conflicts
}

// DetectConfigPortConflicts extracts all enabled listening services from cfg
// (WebUI, OneBot HTTP/WS, and extra server-kind adapters) and detects overlaps.
func DetectConfigPortConflicts(cfg *FileConfig) []PortConflict {
	if cfg == nil {
		return nil
	}
	endpoints := make([]ListenEndpoint, 0, 1+len(cfg.Instances)*2)
	if cfg.WebUI.Enabled && cfg.WebUI.Port > 0 {
		endpoints = append(endpoints, ListenEndpoint{
			Name:    "webui",
			Host:    cfg.WebUI.Host,
			Port:    cfg.WebUI.Port,
			Enabled: true,
		})
	}
	for _, inst := range cfg.Instances {
		if !inst.Enabled {
			continue
		}
		hasServerHTTP := false
		hasServerWS := false
		for _, srv := range inst.OneBot.Servers {
			if srv.ID == "http" {
				hasServerHTTP = true
			}
			if srv.ID == "ws" {
				hasServerWS = true
			}
			if srv.Kind != "http" && srv.Kind != "ws-server" {
				continue
			}
			if srv.Enabled && srv.Port > 0 {
				name := srv.ID
				if name == "" {
					name = srv.Kind
				}
				endpoints = append(endpoints, ListenEndpoint{
					Name:    inst.ID + "." + name,
					Host:    srv.Host,
					Port:    srv.Port,
					Enabled: true,
				})
			}
		}
		if !hasServerHTTP && inst.OneBot.HTTP.Enabled && inst.OneBot.HTTP.Port > 0 {
			endpoints = append(endpoints, ListenEndpoint{
				Name:    inst.ID + ".http",
				Host:    inst.OneBot.HTTP.Host,
				Port:    inst.OneBot.HTTP.Port,
				Enabled: true,
			})
		}
		if !hasServerWS && inst.OneBot.WS.Enabled && inst.OneBot.WS.Port > 0 {
			endpoints = append(endpoints, ListenEndpoint{
				Name:    inst.ID + ".ws",
				Host:    inst.OneBot.WS.Host,
				Port:    inst.OneBot.WS.Port,
				Enabled: true,
			})
		}
	}
	return DetectPortConflicts(endpoints)
}
