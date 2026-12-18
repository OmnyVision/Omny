package protocol

import (
	"net"
	"net/netip"
	"strconv"
	"strings"
	"unicode"
)

func ValidLogAddress(address string) bool {
	if strings.IndexFunc(address, unicode.IsSpace) >= 0 {
		return false
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" {
		return false
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Is6() == strings.HasPrefix(address, "[")
	}
	host = strings.TrimSuffix(host, ".")
	if len(host) > 253 || strings.HasPrefix(address, "[") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return false
			}
		}
	}
	return true
}
