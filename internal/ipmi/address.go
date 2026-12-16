package ipmi

import (
	"context"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"time"
)

// Resolver is the part of net.Resolver this package needs.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

var (
	hostPattern    = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)
	numericPattern = regexp.MustCompile(`^(0[xX][0-9A-Fa-f]*|[0-9]+)$`)
	broadcast      = netip.AddrFrom4([4]byte{255, 255, 255, 255})
)

// AllowedAddress refuses everything that cannot be a BMC on a management network: the manager itself,
// link-local (cloud metadata included), multicast, broadcast, unspecified and zoned addresses.
func AllowedAddress(a netip.Addr) bool {
	if !a.IsValid() || a.Zone() != "" {
		return false
	}
	a = a.Unmap()
	return !a.IsLoopback() && !a.IsLinkLocalUnicast() && !a.IsMulticast() && !a.IsUnspecified() &&
		!a.IsInterfaceLocalMulticast() && a != broadcast && !(a.Is4() && a.As4()[0] == 0)
}

// ValidAddress checks the text an administrator typed: an IP literal or a DNS name. It does no lookup.
func ValidAddress(s string) bool {
	if a, err := netip.ParseAddr(s); err == nil {
		return AllowedAddress(a)
	}
	if len(s) > 253 || !hostPattern.MatchString(s) {
		return false
	}
	// "127.1" or "0x7f000001" are IPv4 addresses for some resolvers: a name never ends with a number.
	return !numericPattern.MatchString(s[strings.LastIndexByte(s, '.')+1:])
}

// ResolveAddress turns the configured address into the IP to contact. A name is refused if any of its
// addresses is not allowed.
func ResolveAddress(ctx context.Context, r Resolver, s string) (netip.Addr, error) {
	if !ValidAddress(s) {
		return netip.Addr{}, ErrBadAddress
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Unmap(), nil
	}
	if r == nil {
		r = net.DefaultResolver
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := r.LookupNetIP(ctx, "ip", s)
	if err != nil || len(addrs) == 0 {
		return netip.Addr{}, ErrConnect
	}
	for _, a := range addrs {
		if !AllowedAddress(a) {
			return netip.Addr{}, ErrBadAddress
		}
	}
	return addrs[0].Unmap(), nil
}
