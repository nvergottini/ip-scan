package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

// maxAddresses is the size of a class C (/24) network, the largest scan allowed.
const maxAddresses = 256

// parseTargets expands a target into the IPv4 addresses to scan, in order.
// Accepted forms:
//
//	192.168.1.10              single address
//	192.168.1.0/24            subnet, /24 to /32
//	192.168.1.0/22            the /24 holding the address, in a larger network
//	192.168.1.10-192.168.1.50 range of full addresses
//	192.168.1.10-50           range by last octet
//
// For subnets of /30 and larger the network and broadcast addresses are
// left out; /31 and /32 keep every address. A prefix shorter than /24 gives
// the size of the network the address belongs to: only the /24 holding the
// address is scanned, and only that network's own network and broadcast
// addresses are left out, so x.x.x.0 and x.x.x.255 are scanned when they are
// ordinary hosts. Every address must be private (RFC 1918).
func parseTargets(s string) ([]netip.Addr, error) {
	s = strings.TrimSpace(s)
	var addrs []netip.Addr
	var err error
	switch {
	case strings.Contains(s, "/"):
		addrs, err = parseCIDR(s)
	case strings.Contains(s, "-"):
		addrs, err = parseRange(s)
	default:
		var a netip.Addr
		a, err = parseIPv4(s)
		addrs = []netip.Addr{a}
	}
	if err != nil {
		return nil, err
	}
	for _, a := range addrs {
		if !isRFC1918(a) {
			return nil, fmt.Errorf("%s is not a private address; only 10.0.0.0/8, "+
				"172.16.0.0/12 and 192.168.0.0/16 (RFC 1918) can be scanned", a)
		}
	}
	return addrs, nil
}

// rfc1918 lists the private IPv4 address blocks from RFC 1918.
var rfc1918 = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
}

func isRFC1918(a netip.Addr) bool {
	for _, p := range rfc1918 {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// inRFC1918 reports whether the whole of p lies in one private block.
func inRFC1918(p netip.Prefix) bool {
	for _, r := range rfc1918 {
		if r.Bits() <= p.Bits() && r.Contains(p.Addr()) {
			return true
		}
	}
	return false
}

func b2u(b bool) uint32 {
	if b {
		return 1
	}
	return 0
}

func parseCIDR(s string) ([]netip.Addr, error) {
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return nil, fmt.Errorf("invalid subnet %q", s)
	}
	if !p.Addr().Is4() {
		return nil, fmt.Errorf("invalid subnet %q: only IPv4 is supported", s)
	}
	if p.Bits() < 24 && !inRFC1918(p.Masked()) {
		return nil, fmt.Errorf("network %s is not private; only 10.0.0.0/8, "+
			"172.16.0.0/12 and 192.168.0.0/16 (RFC 1918) can be scanned", p.Masked())
	}
	network := toUint(p.Masked().Addr())
	broadcast := network + (1 << (32 - p.Bits())) - 1
	// The scan covers the subnet itself, or for a larger network the /24
	// holding the address.
	scanned := p.Masked()
	if p.Bits() < 24 {
		scanned = netip.PrefixFrom(p.Addr(), 24).Masked()
	}
	first := toUint(scanned.Addr())
	last := first + (1 << (32 - scanned.Bits())) - 1
	if p.Bits() <= 30 {
		first += b2u(first == network)
		last -= b2u(last == broadcast)
	}
	return expand(first, last), nil
}

func parseRange(s string) ([]netip.Addr, error) {
	lo, hi, _ := strings.Cut(s, "-")
	start, err := parseIPv4(strings.TrimSpace(lo))
	if err != nil {
		return nil, err
	}
	hi = strings.TrimSpace(hi)
	var end netip.Addr
	if n, err := strconv.Atoi(hi); err == nil && !strings.Contains(hi, ".") {
		if n < 0 || n > 255 {
			return nil, fmt.Errorf("invalid range end %q", hi)
		}
		b := start.As4()
		b[3] = byte(n)
		end = netip.AddrFrom4(b)
	} else if end, err = parseIPv4(hi); err != nil {
		return nil, err
	}
	first, last := toUint(start), toUint(end)
	if last < first {
		return nil, fmt.Errorf("invalid range %q: end is before start", s)
	}
	if last-first+1 > maxAddresses {
		return nil, fmt.Errorf("range %q has %d addresses; the maximum is %d (a /24)", s, last-first+1, maxAddresses)
	}
	return expand(first, last), nil
}

func parseIPv4(s string) (netip.Addr, error) {
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("invalid IP address %q", s)
	}
	if !a.Is4() {
		return netip.Addr{}, errors.New("only IPv4 addresses are supported: " + s)
	}
	return a, nil
}

func toUint(a netip.Addr) uint32 {
	b := a.As4()
	return binary.BigEndian.Uint32(b[:])
}

func expand(first, last uint32) []netip.Addr {
	addrs := make([]netip.Addr, 0, last-first+1)
	for n := uint64(first); n <= uint64(last); n++ {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(n))
		addrs = append(addrs, netip.AddrFrom4(b))
	}
	return addrs
}
