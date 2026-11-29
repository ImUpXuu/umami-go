package ingest

import "net/netip"

// netIP parses a plain address for the mmdb reader; unparseable input yields
// the zero Addr, which Lookup treats as "not found".
func netIP(ip string) netip.Addr {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return netip.Addr{}
	}
	return a
}
