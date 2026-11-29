package ingest

import (
	"net/netip"
	"strings"
)

// IP extraction ports src/lib/ip.ts. The order of the headers and the
// TRUSTED_PROXIES behaviour are part of the observable ingestion path because
// the client IP feeds the session id hash: getting it wrong splits sessions.

// ipAddressHeaders is IP_ADDRESS_HEADERS (src/lib/ip.ts:3-17). The cloud-only
// custom header is prepended when CLOUD_MODE is on.
var ipAddressHeaders = []string{
	"true-client-ip",            // CDN
	"cf-connecting-ip",          // Cloudflare
	"fastly-client-ip",          // Fastly
	"x-nf-client-connection-ip", // Netlify
	"do-connecting-ip",          // Digital Ocean
	"x-real-ip",                 // Reverse proxy
	"x-appengine-user-ip",       // Google App Engine
	"x-forwarded-for",
	"forwarded",
	"x-client-ip",
	"x-cluster-client-ip",
	"x-forwarded",
}

// IPConfig carries the environment switches ip.ts reads.
type IPConfig struct {
	CloudMode      bool
	TrustedProxies string
	ClientIPHeader string
	// RemoteAddr is the socket peer (host:port). The reference reads it from
	// Next's request context (`request.ip`), so it is the fallback when no header
	// carries an address.
	RemoteAddr string
}

// GetIPAddress mirrors getIpAddress(headers): the first header holding a client
// address, honouring CLIENT_IP_HEADER and TRUSTED_PROXIES.
// GetIPAddress mirrors getIpAddress(headers).
func GetIPAddress(h headerGetter, cfg IPConfig) string { return getIPAddressHeader(h, cfg) }

func getIPAddressHeader(h headerGetter, cfg IPConfig) string {
	if cfg.ClientIPHeader != "" {
		if v := h.Get(cfg.ClientIPHeader); v != "" {
			return parseHeaderValue(strings.ToLower(cfg.ClientIPHeader), v, cfg)
		}
	}

	fallback := ""
	headers := ipAddressHeaders
	if cfg.CloudMode {
		headers = append([]string{"x-umami-client-ip"}, headers...)
	}
	for _, name := range headers {
		value := h.Get(name)
		if value == "" {
			continue
		}
		ip := parseHeaderValue(name, value, cfg)
		if isTrustedProxy(ip, cfg) {
			if fallback == "" {
				fallback = ip
			}
			continue
		}
		return ip
	}
	if fallback != "" {
		return fallback
	}
	if cfg.RemoteAddr != "" {
		return resolveIP(cfg.RemoteAddr)
	}
	return ""
}

func parseHeaderValue(header, value string, cfg IPConfig) string {
	switch header {
	case "x-forwarded-for":
		parts := splitTrim(value, ",")
		return pickFromChain(parts, cfg)
	case "forwarded":
		return pickFromChain(parseForwarded(value), cfg)
	}
	return resolveIP(value)
}

// parseForwarded extracts the `for=` node of each RFC 7239 element.
func parseForwarded(value string) []string {
	var out []string
	for _, element := range strings.Split(value, ",") {
		var pair string
		found := false
		for _, param := range strings.Split(element, ";") {
			p := strings.TrimSpace(param)
			if len(p) >= 4 && strings.EqualFold(p[:4], "for=") {
				pair, found = p, true
				break
			}
		}
		if !found {
			continue
		}
		node := strings.TrimSpace(pair[4:])
		if len(node) >= 2 && node[0] == '"' && node[len(node)-1] == '"' {
			node = node[1 : len(node)-1]
		}
		if node == "" || strings.EqualFold(node, "unknown") || strings.HasPrefix(node, "_") {
			out = append(out, "")
			continue
		}
		out = append(out, node)
	}
	return out
}

// pickFromChain implements pickFromChain(): right-to-left past trusted proxies
// when TRUSTED_PROXIES is configured, otherwise the leftmost entry.
func pickFromChain(chain []string, cfg IPConfig) string {
	ips := make([]string, 0, len(chain))
	for _, raw := range chain {
		if raw == "" {
			ips = append(ips, "")
			continue
		}
		ips = append(ips, resolveIP(raw))
	}
	if len(parseTrustedProxies(cfg.TrustedProxies)) > 0 {
		for i := len(ips) - 1; i >= 0; i-- {
			if !isTrustedProxy(ips[i], cfg) {
				return ips[i]
			}
		}
	}
	for _, ip := range ips {
		if ip != "" {
			return ip
		}
	}
	return ""
}

// resolveIP mirrors resolveIp(): parse as-is, else strip the port/brackets.
func resolveIP(ip string) string {
	if ip == "" {
		return ""
	}
	if norm, ok := normalizeIP(ip); ok {
		return norm
	}
	stripped := unbracket(stripPort(ip))
	if stripped != ip {
		if norm, ok := normalizeIP(stripped); ok {
			return norm
		}
		return stripped
	}
	return ip
}

// normalizeIP mirrors normalizeIp(): canonical form, IPv4-mapped IPv6 collapsed.
func normalizeIP(ip string) (string, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return "", false
	}
	addr = addr.Unmap()
	return addr.String(), true
}

func unbracket(ip string) string {
	if strings.HasPrefix(ip, "[") && strings.HasSuffix(ip, "]") {
		return ip[1 : len(ip)-1]
	}
	return ip
}

// stripPort mirrors stripPort(): drop ":port" from IPv4:port / host:port and
// keep "[v6]:port" bracketed.
func stripPort(ip string) string {
	if ip == "" {
		return ip
	}
	if strings.HasPrefix(ip, "[") {
		if end := strings.Index(ip, "]"); end != -1 {
			return ip[:end+1]
		}
	}
	idx := strings.LastIndex(ip, ":")
	if idx != -1 {
		head := ip[:idx]
		if strings.Contains(ip, ".") || isHostLike(head) {
			return head
		}
	}
	return ip
}

func isHostLike(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if isAlpha(c) || isDigit(c) || c == '.' || c == '-' {
			continue
		}
		return false
	}
	return true
}

// trusted proxy presets (src/lib/ip.ts:85-89).
var trustedProxyPresets = map[string][]string{
	"loopback":  {"127.0.0.0/8", "::1/128"},
	"linklocal": {"169.254.0.0/16", "fe80::/10"},
	"private":   {"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7"},
}

func parseTrustedProxies(value string) []netip.Prefix {
	if value == "" {
		return nil
	}
	var out []netip.Prefix
	for _, entry := range strings.Split(value, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		entries := []string{entry}
		if preset, ok := trustedProxyPresets[strings.ToLower(entry)]; ok {
			entries = preset
		}
		for _, e := range entries {
			if strings.Contains(e, "/") {
				if p, err := netip.ParsePrefix(e); err == nil {
					out = append(out, p)
				}
				continue
			}
			addr, err := netip.ParseAddr(e)
			if err != nil {
				continue
			}
			addr = addr.Unmap()
			bits := 128
			if addr.Is4() {
				bits = 32
			}
			out = append(out, netip.PrefixFrom(addr, bits))
		}
	}
	return out
}

func isTrustedProxy(ip string, cfg IPConfig) bool {
	prefixes := parseTrustedProxies(cfg.TrustedProxies)
	if ip == "" || len(prefixes) == 0 {
		return false
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, p := range prefixes {
		pa := p.Addr().Unmap()
		if pa.Is4() != addr.Is4() {
			continue
		}
		if netip.PrefixFrom(pa, p.Bits()).Contains(addr) {
			return true
		}
	}
	return false
}

func splitTrim(s, sep string) []string {
	var out []string
	for _, part := range strings.Split(s, sep) {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// HasBlockedIP mirrors hasBlockedIp(): IGNORE_IP is a comma-separated list of
// addresses and CIDR ranges.
func HasBlockedIP(ip, ignoreIP string) bool {
	if ip == "" || ignoreIP == "" {
		return false
	}
	addr, addrErr := netip.ParseAddr(ip)
	for _, entry := range strings.Split(ignoreIP, ",") {
		entry = strings.TrimSpace(entry)
		if entry == ip {
			return true
		}
		if strings.Contains(entry, "/") {
			if addrErr != nil {
				continue
			}
			prefix, err := netip.ParsePrefix(entry)
			if err != nil {
				continue
			}
			a := addr.Unmap()
			if prefix.Addr().Unmap().Is4() != a.Is4() {
				continue
			}
			if netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()).Contains(a) {
				return true
			}
		}
	}
	return false
}

// IsLocalIP mirrors is-localhost-ip for the address families that matter here:
// loopback, private v4 ranges and unique-local / link-local v6. The reference
// only calls it to skip geo lookups, so a hostname can never reach it
// (getLocation has already validated the value with ipaddr.isValid).
func IsLocalIP(ip string) bool {
	addr, err := netip.ParseAddr(stripPort(ip))
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
		return true
	}
	if addr.Is4() {
		b := addr.As4()
		// 169.254.0.0/16 is covered above; 0.0.0.0/8 and multicast are not "local
		// websites" but the reference returns false for them, so keep false.
		_ = b
	}
	return false
}
