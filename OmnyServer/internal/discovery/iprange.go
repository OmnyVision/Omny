package discovery

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// ParseIPRange разворачивает диапазон IP в список отдельных адресов.
// Поддерживаемые формы: "192.168.1.1-254", "192.168.1.0/24", "10.0.0.1".
func ParseIPRange(r string) ([]string, error) {
	r = strings.TrimSpace(r)
	if r == "" {
		return nil, fmt.Errorf("empty range")
	}

	if strings.Contains(r, "/") {
		ip, ipnet, err := net.ParseCIDR(r)
		if err != nil {
			return nil, err
		}
		var out []string
		for ip := ip.Mask(ipnet.Mask); ipnet.Contains(ip); incIP(ip) {
			out = append(out, ip.String())
		}
		return out, nil
	}

	if !strings.Contains(r, "-") {
		if net.ParseIP(r) == nil {
			return nil, fmt.Errorf("invalid IP %q", r)
		}
		return []string{r}, nil
	}

	// Диапазон "a.b.c.start-end".
	base, endStr, ok := strings.Cut(r, "-")
	if !ok {
		return nil, fmt.Errorf("invalid range %q", r)
	}
	base = strings.TrimSuffix(base, ".")
	lastDot := strings.LastIndexByte(base, '.')
	if lastDot < 0 {
		return nil, fmt.Errorf("invalid range %q", r)
	}
	prefix := base[:lastDot+1]
	startStr := base[lastDot+1:]
	start, err := strconv.Atoi(startStr)
	if err != nil {
		return nil, err
	}
	end, err := strconv.Atoi(endStr)
	if err != nil {
		return nil, err
	}
	if start > end || start < 0 || end > 255 {
		return nil, fmt.Errorf("invalid range %q", r)
	}

	var out []string
	for i := start; i <= end; i++ {
		out = append(out, prefix+strconv.Itoa(i))
	}
	return out, nil
}

func incIP(ip net.IP) {
	for i := len(ip) - 1; i >= 0; i-- {
		ip[i]++
		if ip[i] > 0 {
			break
		}
	}
}
