package network

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

type dialFunc func(context.Context, string, string) (net.Conn, error)

func dnsServers(list []string) ([]netip.AddrPort, error) {
	var out []netip.AddrPort
	for _, s := range list {
		if ip, err := netip.ParseAddr(s); err == nil {
			s = netip.AddrPortFrom(ip, 53).String()
		}
		ap, err := netip.ParseAddrPort(s)
		if err != nil || ap.Port() == 0 || ap.Addr().IsUnspecified() {
			return nil, fmt.Errorf("DNS server must be an IP or IP:port: %q", s)
		}
		out = append(out, ap)
	}
	return out, nil
}

// lookup sends framed DNS queries over the exact transport, avoiding host DNS,
// search suffixes, and implicit fallback to another interface.
func lookup(ctx context.Context, host string, servers []netip.AddrPort, dial dialFunc) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{ip.Unmap()}, nil
	}
	if len(servers) == 0 {
		return nil, errors.New("tunnel DNS server required to resolve names")
	}
	name, err := dnsmessage.NewName(strings.TrimSuffix(host, ".") + ".")
	if err != nil {
		return nil, err
	}
	var causes error
	for _, ns := range servers {
		type reply struct {
			ips []netip.Addr
			err error
		}
		replies := make(chan reply, 2)
		for _, qtype := range []dnsmessage.Type{dnsmessage.TypeA, dnsmessage.TypeAAAA} {
			go func() {
				ips, err := query(ctx, ns, name, qtype, dial)
				replies <- reply{ips, err}
			}()
		}
		var ips []netip.Addr
		for range 2 {
			res := <-replies
			ips = append(ips, res.ips...)
			causes = errors.Join(causes, res.err)
		}
		if len(ips) > 0 {
			return ips, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	if causes != nil {
		return nil, causes
	}
	return nil, &net.DNSError{Name: host, IsNotFound: true, Err: "no address"}
}

func query(ctx context.Context, server netip.AddrPort, name dnsmessage.Name, qtype dnsmessage.Type, dial dialFunc) ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var id [2]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	q := dnsmessage.Question{Name: name, Type: qtype, Class: dnsmessage.ClassINET}
	req := dnsmessage.Message{Header: dnsmessage.Header{ID: binary.BigEndian.Uint16(id[:]), RecursionDesired: true}, Questions: []dnsmessage.Question{q}}
	data, err := req.AppendPack(make([]byte, 2))
	if err != nil {
		return nil, err
	}
	binary.BigEndian.PutUint16(data, uint16(len(data)-2))
	c, err := dial(ctx, "tcp", server.String())
	if err != nil {
		return nil, err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	if _, err = c.Write(data); err != nil {
		return nil, err
	}
	if _, err = io.ReadFull(c, data[:2]); err != nil {
		return nil, err
	}
	data = make([]byte, binary.BigEndian.Uint16(data[:2]))
	if _, err = io.ReadFull(c, data); err != nil {
		return nil, err
	}
	var resp dnsmessage.Message
	if err = resp.Unpack(data); err != nil {
		return nil, err
	}
	if !resp.Response || resp.ID != req.ID || resp.RCode != dnsmessage.RCodeSuccess || resp.Truncated || len(resp.Questions) != 1 || resp.Questions[0] != q {
		return nil, fmt.Errorf("invalid DNS reply from %s (%s)", server, resp.RCode)
	}
	current := name.String()
	for range 16 {
		var ips []netip.Addr
		var cname string
		for _, answer := range resp.Answers {
			if !strings.EqualFold(answer.Header.Name.String(), current) {
				continue
			}
			switch v := answer.Body.(type) {
			case *dnsmessage.CNAMEResource:
				cname = v.CNAME.String()
			case *dnsmessage.AResource:
				if qtype == dnsmessage.TypeA {
					ips = append(ips, netip.AddrFrom4(v.A))
				}
			case *dnsmessage.AAAAResource:
				if qtype == dnsmessage.TypeAAAA {
					ips = append(ips, netip.AddrFrom16(v.AAAA))
				}
			}
		}
		if len(ips) > 0 || cname == "" {
			return ips, nil
		}
		current = cname
	}
	return nil, errors.New("DNS alias chain too long")
}

func dialResolved(ctx context.Context, network, addr string, servers []netip.AddrPort, dial dialFunc) (net.Conn, error) {
	if err := checkTCP(network); err != nil {
		return nil, err
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return nil, errors.New("invalid target port")
	}
	ips, err := lookup(ctx, host, servers, dial)
	if err != nil {
		return nil, err
	}
	err = errors.New("no suitable address for " + network)
	for _, ip := range ips {
		if !allowsFamily(network, ip) {
			continue
		}
		c, dialErr := dial(ctx, network, net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return c, nil
		}
		err = dialErr
	}
	return nil, err
}
