package auth

import (
	"net/netip"
	"strings"
)

const maxHostNameLength = 253

// ParseHost returns the host name in the Host of a request or in a setting,
// normalized, and an empty name for an address. ok is false when hostport is
// neither, and an IPv6 address parses only in brackets.
func ParseHost(hostport string) (name string, ok bool) {
	if rest, bracketed := strings.CutPrefix(hostport, "["); bracketed {
		return "", isBracketedIPv6(rest)
	}

	// An unbracketed IPv6 address leaves a colon in the port and fails here.
	host, port, _ := strings.Cut(hostport, ":")
	if !isPort(port) {
		return "", false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return "", true
	}

	// The characters are checked before lowercasing because strings.ToLower
	// turns the Kelvin sign into an ASCII k.
	host = strings.TrimSuffix(host, ".")
	if !isHostName(host) {
		return "", false
	}
	return strings.ToLower(host), true
}

// isBracketedIPv6 reports whether rest, which follows the opening bracket, is
// an IPv6 address, the closing bracket, and an optional port.
func isBracketedIPv6(rest string) bool {
	host, tail, closed := strings.Cut(rest, "]")
	if !closed {
		return false
	}
	if tail != "" {
		port, hasColon := strings.CutPrefix(tail, ":")
		if !hasColon || !isPort(port) {
			return false
		}
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Is6() && addr.Zone() == ""
}

func isPort(port string) bool {
	return strings.Trim(port, "0123456789") == ""
}

func isHostName(host string) bool {
	if len(host) > maxHostNameLength {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if label == "" {
			return false
		}
		for i := range len(label) {
			if !isLabelByte(label[i]) {
				return false
			}
		}
	}
	return true
}

func isLabelByte(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '-' || c == '_'
}
