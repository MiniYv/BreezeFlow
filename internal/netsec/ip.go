package netsec

import (
	"net/netip"
	"strings"
)

// IsPrivateOrReservedAddr reports whether addr falls in any private, loopback,
// link-local, metadata, multicast, documentation, benchmark, or otherwise
// non-public address range. Invalid addresses fail closed (return true).
func IsPrivateOrReservedAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.WithZone("")
	if addr.Is4() {
		return isPrivateOrReservedV4(addr.As4())
	}
	if addr.Is6() {
		return isPrivateOrReservedV6(addr.As16())
	}
	return true
}

// IsPrivateOrReservedIP parses raw as an IPv4 or IPv6 literal and reports
// whether it is private, reserved, obfuscated, or invalid. All unparseable or
// non-canonical inputs (such as leading-zero octal IPv4, integer/hex IPv4, or
// shorthand IPv4) fail closed and return true.
func IsPrivateOrReservedIP(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return true
	}
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		s = s[1 : len(s)-1]
	}
	if s == "" {
		return true
	}

	if !strings.ContainsRune(s, ':') {
		b, ok := parseStrictIPv4(s)
		if !ok {
			return true
		}
		return isPrivateOrReservedV4(b)
	}

	// IPv6: strip optional %zone suffix (must be non-empty if '%' is present).
	if idx := strings.IndexByte(s, '%'); idx >= 0 {
		if idx == len(s)-1 {
			return true
		}
		s = s[:idx]
	}
	addr, err := netip.ParseAddr(s)
	if err != nil || !addr.IsValid() || !addr.Is6() {
		return true
	}
	return isPrivateOrReservedV6(addr.As16())
}

// parseStrictIPv4 parses strict dotted-quad IPv4 while explicitly rejecting
// leading-zero octal segments (e.g. 0177.0.0.1, 127.000.000.001), shorthand
// forms (127.1), hex, and integer encodings.
func parseStrictIPv4(s string) ([4]byte, bool) {
	var out [4]byte
	parts := strings.Split(s, ".")
	if len(parts) != 4 {
		return out, false
	}
	for i, part := range parts {
		if len(part) == 0 || len(part) > 3 {
			return out, false
		}
		if len(part) > 1 && part[0] == '0' {
			return out, false
		}
		val := 0
		for j := 0; j < len(part); j++ {
			c := part[j]
			if c < '0' || c > '9' {
				return out, false
			}
			val = val*10 + int(c-'0')
		}
		if val > 255 {
			return out, false
		}
		out[i] = byte(val)
	}
	return out, true
}

func isPrivateOrReservedV4(b [4]byte) bool {
	a, b1, c := b[0], b[1], b[2]
	switch {
	case a == 0: // 0.0.0.0/8 ("this" network)
		return true
	case a == 10: // 10.0.0.0/8 (RFC 1918)
		return true
	case a == 100 && b1 >= 64 && b1 <= 127: // 100.64.0.0/10 (CGNAT / shared / cloud metadata)
		return true
	case a == 127: // 127.0.0.0/8 (loopback)
		return true
	case a == 169 && b1 == 254: // 169.254.0.0/16 (link-local / cloud metadata)
		return true
	case a == 172 && b1 >= 16 && b1 <= 31: // 172.16.0.0/12 (RFC 1918)
		return true
	case a == 192 && b1 == 0 && c == 0: // 192.0.0.0/24 (IETF protocol assignments)
		return true
	case a == 192 && b1 == 0 && c == 2: // 192.0.2.0/24 (TEST-NET-1)
		return true
	case a == 192 && b1 == 88 && c == 99: // 192.88.99.0/24 (6to4 relay anycast)
		return true
	case a == 192 && b1 == 168: // 192.168.0.0/16 (RFC 1918)
		return true
	case a == 198 && (b1 == 18 || b1 == 19): // 198.18.0.0/15 (benchmarking)
		return true
	case a == 198 && b1 == 51 && c == 100: // 198.51.100.0/24 (TEST-NET-2)
		return true
	case a == 203 && b1 == 0 && c == 113: // 203.0.113.0/24 (TEST-NET-3)
		return true
	case a >= 224: // 224.0.0.0/4 (multicast) + 240.0.0.0/4 (reserved / broadcast)
		return true
	default:
		return false
	}
}

func isPrivateV4Pair(hi, lo uint16) bool {
	return isPrivateOrReservedV4([4]byte{
		byte(hi >> 8), byte(hi),
		byte(lo >> 8), byte(lo),
	})
}

func isPrivateOrReservedV6(b [16]byte) bool {
	var g [8]uint16
	for i := 0; i < 8; i++ {
		g[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
	}

	// Unspecified (::) and loopback (::1).
	if g[0] == 0 && g[1] == 0 && g[2] == 0 && g[3] == 0 &&
		g[4] == 0 && g[5] == 0 && g[6] == 0 && (g[7] == 0 || g[7] == 1) {
		return true
	}

	// IPv4-mapped ::ffff:0:0/96
	if g[0] == 0 && g[1] == 0 && g[2] == 0 && g[3] == 0 && g[4] == 0 && g[5] == 0xffff {
		return isPrivateV4Pair(g[6], g[7])
	}

	// IPv4-compatible ::/96
	if g[0] == 0 && g[1] == 0 && g[2] == 0 && g[3] == 0 && g[4] == 0 && g[5] == 0 {
		return isPrivateV4Pair(g[6], g[7])
	}

	// IPv4-translated ::ffff:0:0:0/96
	if g[0] == 0 && g[1] == 0 && g[2] == 0 && g[3] == 0 && g[4] == 0xffff && g[5] == 0 {
		return isPrivateV4Pair(g[6], g[7])
	}

	// NAT64 well-known prefix 64:ff9b::/96
	if g[0] == 0x0064 && g[1] == 0xff9b && g[2] == 0 && g[3] == 0 && g[4] == 0 && g[5] == 0 {
		return isPrivateV4Pair(g[6], g[7])
	}

	// NAT64 local-use prefix 64:ff9b:1::/48
	if g[0] == 0x0064 && g[1] == 0xff9b && g[2] == 0x0001 {
		return true
	}

	// 6to4 2002::/16 embeds an IPv4 address in g[1], g[2].
	if g[0] == 0x2002 && isPrivateV4Pair(g[1], g[2]) {
		return true
	}

	// Teredo 2001:0000::/32 embeds server IPv4 in g[2], g[3] and client IPv4
	// in g[6], g[7] (both raw and RFC 4380 bitwise-inverted ^0xffff).
	if g[0] == 0x2001 && g[1] == 0x0000 {
		if isPrivateV4Pair(g[2], g[3]) ||
			isPrivateV4Pair(g[6], g[7]) ||
			isPrivateV4Pair(g[6]^0xffff, g[7]^0xffff) {
			return true
		}
	}

	// ISATAP embeds an IPv4 address in g[6], g[7] when interface ID starts
	// with 0000:5efe or 0200:5efe.
	if (g[4] == 0x0000 || g[4] == 0x0200) && g[5] == 0x5efe {
		if isPrivateV4Pair(g[6], g[7]) {
			return true
		}
	}

	// Reserved / non-global IPv6 prefixes.
	switch {
	case g[0]&0xfe00 == 0xfc00: // fc00::/7 (ULA, includes fd00:ec2::254)
		return true
	case g[0]&0xffc0 == 0xfe80: // fe80::/10 (link-local)
		return true
	case g[0]&0xffc0 == 0xfec0: // fec0::/10 (deprecated site-local)
		return true
	case g[0]&0xff00 == 0xff00: // ff00::/8 (multicast)
		return true
	case g[0] == 0x0100 && g[1] == 0 && g[2] == 0 && g[3] == 0: // 100::/64 (discard-only)
		return true
	case g[0] == 0x2001 && g[1] == 0x0db8: // 2001:db8::/32 (documentation)
		return true
	case g[0] == 0x2001 && g[1] == 0x0002 && g[2] == 0x0000: // 2001:2::/48 (benchmarking)
		return true
	default:
		return false
	}
}

// looksLikeIPLiteral reports whether a normalized hostname is either an IPv6
// literal or a numeric/octal/hex IPv4-like literal (since valid public DNS TLDs
// cannot be all-numeric or hex-prefixed integers).
func looksLikeIPLiteral(host string) bool {
	if host == "" {
		return false
	}
	if strings.ContainsRune(host, ':') {
		return true
	}
	parts := strings.Split(host, ".")
	if len(parts) == 0 || len(parts) > 4 {
		return false
	}
	for _, p := range parts {
		if !isNumericOrHexLabel(p) {
			return false
		}
	}
	return true
}

func isNumericOrHexLabel(s string) bool {
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		if len(s) <= 2 {
			return false
		}
		for i := 2; i < len(s); i++ {
			c := s[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return false
			}
		}
		return true
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
