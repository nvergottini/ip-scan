package main

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/netip"
	"runtime"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

// Pinger reports whether an address answers ICMP echo requests.
type Pinger interface {
	// Ping sends up to count echo requests, waiting up to timeout for a
	// reply to each, and returns true as soon as any reply arrives.
	Ping(ctx context.Context, addr netip.Addr, count int, timeout time.Duration) bool
}

// icmpPinger sends ICMP echo requests from a socket of the given network:
// "udp4" for unprivileged ICMP sockets (Linux with a suitable
// net.ipv4.ping_group_range, and macOS) or "ip4:icmp" for raw sockets, which
// need root or CAP_NET_RAW.
type icmpPinger struct {
	network string
}

// newICMPPinger picks the first socket type this process may open.
func newICMPPinger() (*icmpPinger, error) {
	networks := []string{"udp4", "ip4:icmp"}
	if runtime.GOOS == "windows" {
		networks = []string{"ip4:icmp"} // Windows has no unprivileged ICMP sockets
	}
	var errs []error
	for _, network := range networks {
		c, err := icmp.ListenPacket(network, "0.0.0.0")
		if err == nil {
			c.Close()
			return &icmpPinger{network: network}, nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", network, err))
	}
	return nil, fmt.Errorf("cannot open an ICMP socket (%w); %s", errors.Join(errs...), permissionHint(runtime.GOOS))
}

// permissionHint says how to get permission to send pings on goos.
func permissionHint(goos string) string {
	switch goos {
	case "windows":
		return "run ip-scan from an elevated (Administrator) prompt"
	case "linux":
		return "run as root, grant CAP_NET_RAW (sudo setcap cap_net_raw+ep ./ip-scan), " +
			"or allow unprivileged ping with sysctl net.ipv4.ping_group_range"
	default:
		return "run as root"
	}
}

func (p *icmpPinger) Ping(ctx context.Context, addr netip.Addr, count int, timeout time.Duration) bool {
	// Each probe gets its own socket. Unprivileged sockets receive only
	// replies to their own requests; raw sockets see all ICMP traffic, so
	// replies are matched on source, ID and sequence below.
	conn, err := icmp.ListenPacket(p.network, "0.0.0.0")
	if err != nil {
		return false
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	raw := p.network == "ip4:icmp"
	var dst net.Addr = &net.UDPAddr{IP: addr.AsSlice()}
	if raw {
		dst = &net.IPAddr{IP: addr.AsSlice()}
	}
	// The kernel replaces the ID on unprivileged sockets, so it is only
	// checked on raw ones.
	id := rand.IntN(0xffff) + 1
	buf := make([]byte, 1500)

	for seq := 1; seq <= count; seq++ {
		if ctx.Err() != nil {
			return false
		}
		msg := icmp.Message{
			Type: ipv4.ICMPTypeEcho,
			Body: &icmp.Echo{ID: id, Seq: seq, Data: []byte("ip-scan")},
		}
		b, err := msg.Marshal(nil)
		if err != nil {
			return false
		}
		deadline := time.Now().Add(timeout)
		if _, err := conn.WriteTo(b, dst); err != nil {
			// e.g. no route to host: wait out the attempt so that the
			// configured timing still holds, then try again.
			select {
			case <-ctx.Done():
				return false
			case <-time.After(time.Until(deadline)):
			}
			continue
		}
		conn.SetReadDeadline(deadline)
		for {
			n, peer, err := conn.ReadFrom(buf)
			if err != nil {
				break // timeout or closed: this attempt failed
			}
			if peerAddr(peer) != addr {
				continue
			}
			reply, err := icmp.ParseMessage(1, buf[:n]) // 1 = ICMPv4
			if err != nil || reply.Type != ipv4.ICMPTypeEchoReply {
				continue
			}
			echo, ok := reply.Body.(*icmp.Echo)
			if !ok || echo.Seq < 1 || echo.Seq > seq || (raw && echo.ID != id) {
				continue
			}
			return true // a late reply to an earlier attempt counts too
		}
	}
	return false
}

func peerAddr(a net.Addr) netip.Addr {
	var ip net.IP
	switch a := a.(type) {
	case *net.UDPAddr:
		ip = a.IP
	case *net.IPAddr:
		ip = a.IP
	}
	addr, _ := netip.AddrFromSlice(ip)
	return addr.Unmap()
}
