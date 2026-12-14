package authn

import (
	"fmt"
	"net"
	"strings"
)

// IPAllowlist restricts a portal to known networks (SaaS Admin: office / VPN ranges). An empty list
// allows every address, so the feature is opt-in per deployment.
type IPAllowlist struct {
	nets []*net.IPNet
}

// ParseIPAllowlist accepts single addresses ("203.0.113.7", "2001:db8::1") and CIDR ranges ("10.0.0.0/8").
func ParseIPAllowlist(entries []string) (IPAllowlist, error) {
	var l IPAllowlist
	for _, raw := range entries {
		e := strings.TrimSpace(raw)
		if e == "" {
			continue
		}
		if !strings.Contains(e, "/") {
			ip := net.ParseIP(e)
			if ip == nil {
				return IPAllowlist{}, fmt.Errorf("ip allowlist entry %q is not an IP address or CIDR range", raw)
			}
			bits := 128
			if ip.To4() != nil {
				bits = 32
			}
			l.nets = append(l.nets, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
			continue
		}
		_, n, err := net.ParseCIDR(e)
		if err != nil {
			return IPAllowlist{}, fmt.Errorf("ip allowlist entry %q is not an IP address or CIDR range", raw)
		}
		l.nets = append(l.nets, n)
	}
	return l, nil
}

// Enabled reports whether any network is configured.
func (l IPAllowlist) Enabled() bool { return len(l.nets) > 0 }

// Allows reports whether ip may use the portal. With a list configured, an empty or unparsable address is refused.
func (l IPAllowlist) Allows(ip string) bool {
	if !l.Enabled() {
		return true
	}
	parsed := net.ParseIP(strings.TrimSpace(ip))
	if parsed == nil {
		return false
	}
	for _, n := range l.nets {
		if n.Contains(parsed) {
			return true
		}
	}
	return false
}
