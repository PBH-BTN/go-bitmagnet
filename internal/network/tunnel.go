//go:build !light

package network

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"
)

type tunnel struct {
	ips     []netip.Addr
	servers []netip.AddrPort
	timeout time.Duration
	dial    dialFunc
	listen  func(string, netip.AddrPort) (net.PacketConn, error)
	close   func() error
}

func (t *tunnel) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()
	return dialResolved(ctx, network, address, t.servers, t.dial)
}
func (t *tunnel) ListenPacket(ctx context.Context, network, address string) (net.PacketConn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ap, err := packetAddress(network, address)
	if err != nil {
		return nil, err
	}
	for _, ip := range t.ips {
		if ip == ap.Addr() || ap.Addr().IsUnspecified() && ip.Is4() == ap.Addr().Is4() {
			return t.listen(network, netip.AddrPortFrom(ip, ap.Port()))
		}
	}
	return nil, errors.New("requested bind address or address family not available on tunnel")
}
func (t *tunnel) LookupIP(ctx context.Context, host string) ([]netip.Addr, error) {
	return lookup(ctx, host, t.servers, t.dial)
}
func (t *tunnel) Close() error { return t.close() }
