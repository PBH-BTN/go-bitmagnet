package network

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

type proxy struct {
	cfg     TransportConfig
	addr    string
	tlsHost string
	servers []netip.AddrPort
}

func newProxy(cfg TransportConfig) (*proxy, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || u.Hostname() == "" || u.Port() == "" || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("expected proxy URL with an explicit host:port")
	}
	if port, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || port == 0 {
		return nil, errors.New("invalid proxy port")
	}
	if u.User != nil {
		if cfg.Username != "" || cfg.Password != "" {
			return nil, errors.New("ambiguous proxy credentials")
		}
		cfg.Username = u.User.Username()
		cfg.Password, _ = u.User.Password()
	}
	if cfg.Password != "" && cfg.Username == "" {
		return nil, errors.New("proxy password requires username")
	}
	p := &proxy{cfg: cfg, addr: u.Host}
	switch cfg.Type {
	case "http":
		if u.Scheme == "https" {
			p.tlsHost = u.Hostname()
		} else if u.Scheme != "http" {
			return nil, errors.New("expected http or https proxy")
		}
		if strings.Contains(cfg.Username, ":") {
			return nil, errors.New("HTTP Basic username may not contain ':'")
		}
	case "socks5":
		if u.Scheme != "socks5" && u.Scheme != "socks5h" {
			return nil, errors.New("expected socks5 proxy")
		}
		if len(cfg.Username) > 255 || len(cfg.Password) > 255 {
			return nil, errors.New("SOCKS credentials exceed 255 bytes")
		}
	default:
		return nil, errors.New("unsupported proxy")
	}
	p.servers, err = dnsServers(cfg.DNS)
	return p, err
}

func (p *proxy) LookupIP(ctx context.Context, host string) ([]netip.Addr, error) {
	return lookup(ctx, host, p.servers, p.dial)
}

func (p *proxy) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if err := checkTCP(network); err != nil {
		return nil, err
	}
	if p.cfg.RemoteDNS != nil && !*p.cfg.RemoteDNS {
		return dialResolved(ctx, network, address, p.servers, p.dial)
	}
	return p.dial(ctx, network, address)
}

func (p *proxy) dial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if n, e := strconv.ParseUint(port, 10, 16); e != nil || n == 0 || host == "" || strings.ContainsAny(host, " \t\r\n/?#@%") {
		return nil, errors.New("invalid proxy destination")
	}
	if ip, e := netip.ParseAddr(host); e == nil && !allowsFamily(network, ip) {
		return nil, errors.New("destination address family mismatch")
	}
	return p.handshake(ctx, func(c net.Conn) (net.Conn, error) {
		if p.cfg.Type == "http" {
			return p.connectHTTP(c, address)
		}
		_, err := p.socks(c, 1, address)
		return c, err
	})
}

// Only the configured proxy endpoint itself is dialed via the host network.
func (p *proxy) handshake(ctx context.Context, fn func(net.Conn) (net.Conn, error)) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, p.cfg.timeout())
	defer cancel()
	var (
		c   net.Conn
		err error
	)
	if p.tlsHost != "" {
		d := tls.Dialer{Config: &tls.Config{ServerName: p.tlsHost}}
		c, err = d.DialContext(ctx, "tcp", p.addr)
	} else {
		c, err = (&net.Dialer{}).DialContext(ctx, "tcp", p.addr)
	}
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	wrapped, err := fn(c)
	if !stop() || ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	return wrapped, nil
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(b []byte) (int, error) { return c.r.Read(b) }

func (p *proxy) connectHTTP(c net.Conn, addr string) (net.Conn, error) {
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: addr}, Host: addr, Header: make(http.Header)}
	if p.cfg.Username != "" {
		auth := base64.StdEncoding.EncodeToString([]byte(p.cfg.Username + ":" + p.cfg.Password))
		req.Header.Set("Proxy-Authorization", "Basic "+auth)
	}
	if err := req.Write(c); err != nil {
		return nil, err
	}
	lr := &io.LimitedReader{R: c, N: 64 * 1024}
	r := bufio.NewReader(lr)
	resp, err := http.ReadResponse(r, req)
	if err != nil {
		return nil, fmt.Errorf("proxy CONNECT: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("proxy CONNECT rejected with status %d", resp.StatusCode)
	}
	// Preserve any unsolicited bytes (e.g. a peer's handshake) read along with the headers.
	if r.Buffered() != 0 {
		lr.N = 1<<63 - 1
		return &bufferedConn{Conn: c, r: r}, nil
	}
	return c, nil
}

func (p *proxy) ListenPacket(ctx context.Context, network, address string) (net.PacketConn, error) {
	if p.cfg.Type != "socks5" {
		return nil, errors.New("HTTP CONNECT cannot carry DHT datagrams")
	}
	local, err := packetAddress(network, address)
	if err != nil {
		return nil, err
	}
	var relay netip.AddrPort
	ctrl, err := p.handshake(ctx, func(c net.Conn) (net.Conn, error) {
		var e error
		relay, e = p.socks(c, 3, "0.0.0.0:0")
		return c, e
	})
	if err != nil {
		return nil, err
	}
	if relay.Addr().IsUnspecified() {
		relay = netip.AddrPortFrom(ctrl.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap(), relay.Port())
	}
	var bind *net.UDPAddr
	if !local.Addr().IsUnspecified() || local.Port() != 0 {
		bind = net.UDPAddrFromAddrPort(local)
		if local.Addr().IsUnspecified() {
			bind.IP = nil
		}
	}
	d := net.Dialer{Timeout: p.cfg.timeout()}
	if bind != nil {
		d.LocalAddr = bind
	}
	c, err := d.DialContext(ctx, "udp", relay.String())
	if err != nil {
		_ = ctrl.Close()
		return nil, err
	}
	pc := &socksPacket{Conn: c, control: ctrl, network: network}
	// RFC 1928 binds the UDP association lifetime to the TCP control stream.
	go func() { var b [1]byte; _, _ = ctrl.Read(b[:]); _ = pc.Close() }()
	return pc, nil
}

func (p *proxy) socks(c net.Conn, cmd byte, address string) (netip.AddrPort, error) {
	var result netip.AddrPort
	method := byte(0)
	if p.cfg.Username != "" {
		method = 2
	}
	if _, err := c.Write([]byte{5, 1, method}); err != nil {
		return result, err
	}
	var reply [4]byte
	if _, err := io.ReadFull(c, reply[:2]); err != nil {
		return result, err
	}
	if reply[0] != 5 || reply[1] != method {
		return result, errors.New("SOCKS5 auth method rejected")
	}
	if method == 2 {
		auth := append([]byte{1, byte(len(p.cfg.Username))}, p.cfg.Username...)
		auth = append(auth, byte(len(p.cfg.Password)))
		auth = append(auth, p.cfg.Password...)
		if _, err := c.Write(auth); err != nil {
			return result, err
		}
		if _, err := io.ReadFull(c, reply[:2]); err != nil {
			return result, err
		}
		if reply[0] != 1 || reply[1] != 0 {
			return result, errors.New("SOCKS5 login rejected")
		}
	}
	host, service, err := net.SplitHostPort(address)
	if err != nil {
		return result, err
	}
	port, err := strconv.ParseUint(service, 10, 16)
	if err != nil {
		return result, err
	}
	req := []byte{5, cmd, 0}
	if ip, e := netip.ParseAddr(host); e == nil {
		req = appendAddress(req, netip.AddrPortFrom(ip.Unmap(), uint16(port)))
	} else {
		if len(host) > 255 {
			return result, errors.New("SOCKS5 hostname too long")
		}
		req = append(req, 3, byte(len(host)))
		req = append(req, host...)
		req = append(req, byte(port>>8), byte(port))
	}
	if _, err = c.Write(req); err != nil {
		return result, err
	}
	if _, err = io.ReadFull(c, reply[:]); err != nil {
		return result, err
	}
	if reply[0] != 5 || reply[1] != 0 || reply[2] != 0 {
		return result, fmt.Errorf("SOCKS5 command %d failed, reply %d", cmd, reply[1])
	}
	length := 4
	switch reply[3] {
	case 1:
	case 4:
		length = 16
	case 3:
		var size [1]byte
		if _, err = io.ReadFull(c, size[:]); err != nil {
			return result, err
		}
		length = int(size[0])
	default:
		return result, errors.New("invalid SOCKS5 bound address type")
	}
	addr := make([]byte, length+2)
	if _, err = io.ReadFull(c, addr); err != nil {
		return result, err
	}
	if cmd != 3 {
		return result, nil
	}
	if reply[3] == 3 {
		return result, errors.New("SOCKS5 UDP relay must return an IP address")
	}
	ip, ok := netip.AddrFromSlice(addr[:length])
	bindPort := uint16(addr[length])<<8 | uint16(addr[length+1])
	if !ok || bindPort == 0 {
		return result, errors.New("invalid SOCKS5 UDP relay address")
	}
	return netip.AddrPortFrom(ip.Unmap(), bindPort), nil
}

func appendAddress(dst []byte, ap netip.AddrPort) []byte {
	atyp := byte(1)
	if ap.Addr().Is6() {
		atyp = 4
	}
	dst = append(dst, atyp)
	dst = append(dst, ap.Addr().AsSlice()...)
	return append(dst, byte(ap.Port()>>8), byte(ap.Port()))
}

type socksPacket struct {
	net.Conn
	control net.Conn
	network string
}

func (c *socksPacket) Close() error {
	err := c.Conn.Close()
	_ = c.control.Close()
	return err
}

func (c *socksPacket) WriteTo(b []byte, a net.Addr) (int, error) {
	dst, ok := a.(*net.UDPAddr)
	if !ok {
		return 0, errors.New("SOCKS5 UDP requires a UDP address")
	}
	ap := dst.AddrPort()
	ip := ap.Addr().Unmap()
	if !ip.IsValid() || !allowsFamily(c.network, ip) || ip.Zone() != "" || ap.Port() == 0 {
		return 0, errors.New("invalid SOCKS5 UDP destination")
	}
	packet := appendAddress(make([]byte, 3, len(b)+22), netip.AddrPortFrom(ip, ap.Port()))
	packet = append(packet, b...)
	n, err := c.Conn.Write(packet)
	if err != nil {
		return 0, err
	}
	if n != len(packet) {
		return 0, io.ErrShortWrite
	}
	return len(b), nil
}

func (c *socksPacket) ReadFrom(b []byte) (int, net.Addr, error) {
	packet := make([]byte, min(len(b)+22, 65535))
	for {
		n, err := c.Conn.Read(packet)
		if err != nil {
			return 0, nil, err
		}
		if n < 10 || packet[0] != 0 || packet[1] != 0 || packet[2] != 0 {
			continue
		} // No fragmentation.
		off := 8
		switch packet[3] {
		case 1:
		case 4:
			off = 20
		default:
			continue
		}
		if n < off+2 {
			continue
		}
		ip, ok := netip.AddrFromSlice(packet[4:off])
		if !ok || !allowsFamily(c.network, ip.Unmap()) {
			continue
		}
		port := uint16(packet[off])<<8 | uint16(packet[off+1])
		src := netip.AddrPortFrom(ip.Unmap(), port)
		return copy(b, packet[off+2:n]), net.UDPAddrFromAddrPort(src), nil
	}
}
