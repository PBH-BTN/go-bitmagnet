package network

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func TestValidateAndLazyRoute(t *testing.T) {
	cfg := Config{Routes: map[string]string{"metadata": "direct"}, Transports: map[string]TransportConfig{
		"http": {Type: "http", URL: "http://127.0.0.1:4567"},
		"wg":   {Type: "wireguard", ConfigFile: "not-loaded.conf"},
	}}
	for _, routes := range []map[string]string{{"clickhouse": "direct"}, {"dht": "http"}, {"http": "absent"}} {
		if err := Validate(Config{Routes: routes, Transports: cfg.Transports}); err == nil {
			t.Fatalf("accepted %v", routes)
		}
	}
	m, err := New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.Route("dht"); err == nil {
		t.Fatal("missing route selected direct")
	}
	a, err := m.Route("metadata")
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Route("metadata")
	if err != nil || a != b || len(m.active) != 1 {
		t.Fatal("unused transport started or dialer not reused")
	}
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Route("metadata"); err == nil {
		t.Fatal("closed manager returned active transport")
	}
}

func tcpServer(t *testing.T, serve func(net.Conn) error) string {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			done <- err
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(4 * time.Second))
		done <- serve(c)
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		if err := <-done; err != nil && !errors.Is(err, net.ErrClosed) {
			t.Error("test proxy:", err)
		}
	})
	return ln.Addr().String()
}

func match(c io.Reader, want []byte) error {
	b := make([]byte, len(want))
	if _, err := io.ReadFull(c, b); err != nil {
		return err
	}
	if !bytes.Equal(b, want) {
		return fmt.Errorf("got %x want %x", b, want)
	}
	return nil
}

func TestHTTPConnect(t *testing.T) {
	addr := tcpServer(t, func(c net.Conn) error {
		req, err := http.ReadRequest(bufio.NewReader(c))
		if err != nil {
			return err
		}
		if req.Method != "CONNECT" || req.Host != "example.invalid:80" || req.Header.Get("Proxy-Authorization") != "Basic dTpw" {
			return errors.New("incorrect CONNECT")
		}
		_, err = io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\npeer handshake")
		return err
	})
	p, err := newProxy(TransportConfig{Type: "http", URL: "http://u:p@" + addr})
	if err != nil {
		t.Fatal(err)
	}
	c, err := p.DialContext(t.Context(), "tcp", "example.invalid:80")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err = match(c, []byte("peer handshake")); err != nil {
		t.Fatal(err)
	}
	if _, err = p.ListenPacket(t.Context(), "udp4", ":0"); err == nil {
		t.Fatal("unexpected HTTP UDP support")
	}
}

func TestProxyFailureClosed(t *testing.T) {
	dest, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer dest.Close()
	addr := tcpServer(t, func(c net.Conn) error {
		if _, err := http.ReadRequest(bufio.NewReader(c)); err != nil {
			return err
		}
		_, err := io.WriteString(c, "HTTP/1.1 403 Forbidden\r\n\r\n")
		return err
	})
	p, err := newProxy(TransportConfig{Type: "http", URL: "http://" + addr})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.DialContext(t.Context(), "tcp", dest.Addr().String()); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("proxy error %v", err)
	}
	if _, err = p.LookupIP(t.Context(), "localhost"); err == nil {
		t.Fatal("host resolver fallback")
	}
}

func TestSOCKSRemoteNameAndAuth(t *testing.T) {
	addr := tcpServer(t, func(c net.Conn) error {
		if err := match(c, []byte{5, 1, 2}); err != nil {
			return err
		}
		_, _ = c.Write([]byte{5, 2})
		if err := match(c, []byte{1, 1, 'u', 1, 'p'}); err != nil {
			return err
		}
		_, _ = c.Write([]byte{1, 0})
		dest := []byte("peer.invalid")
		req := append([]byte{5, 1, 0, 3, byte(len(dest))}, dest...)
		if err := match(c, append(req, 0, 80)); err != nil {
			return err
		}
		_, err := c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80, 42})
		return err
	})
	p, err := newProxy(TransportConfig{Type: "socks5", URL: "socks5://" + addr, Username: "u", Password: "p"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := p.DialContext(t.Context(), "tcp", "peer.invalid:80")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := match(c, []byte{42}); err != nil {
		t.Fatal(err)
	}
}

func TestProxyAuthFailClosed(t *testing.T) {
	for _, test := range []struct {
		name  string
		kind  string
		serve func(net.Conn) error
	}{
		{"HTTP407", "http", func(c net.Conn) error {
			r, err := http.ReadRequest(bufio.NewReader(c))
			if err != nil {
				return err
			}
			if r.Header.Get("Proxy-Authorization") == "" {
				return errors.New("absent proxy credentials")
			}
			_, err = io.WriteString(c, "HTTP/1.1 407 Proxy Authentication Required\r\n\r\n")
			return err
		}},
		{"SOCKSDowngrade", "socks5", func(c net.Conn) error {
			if err := match(c, []byte{5, 1, 2}); err != nil {
				return err
			}
			_, err := c.Write([]byte{5, 0})
			return err
		}},
		{"SOCKSRejected", "socks5", func(c net.Conn) error {
			if err := match(c, []byte{5, 1, 2}); err != nil {
				return err
			}
			_, _ = c.Write([]byte{5, 2})
			if err := match(c, append([]byte{1, 1, 'u', 6}, "secret"...)); err != nil {
				return err
			}
			_, err := c.Write([]byte{1, 1})
			return err
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			sink, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer sink.Close()
			addr := tcpServer(t, test.serve)
			p, err := newProxy(TransportConfig{Type: test.kind, URL: test.kind + "://" + addr, Username: "u", Password: "secret"})
			if err != nil {
				t.Fatal(err)
			}
			if c, err := p.DialContext(t.Context(), "tcp", sink.Addr().String()); err == nil || c != nil || strings.Contains(err.Error(), "secret") {
				t.Fatalf("incorrect auth error: %v", err)
			}
			_ = sink.SetDeadline(time.Now().Add(40 * time.Millisecond))
			if direct, err := sink.Accept(); err == nil {
				direct.Close()
				t.Fatal("destination accepted a direct connection after proxy failure")
			}
		})
	}
}

func TestSOCKSUDPAssociation(t *testing.T) {
	relay, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()
	shutdown := make(chan struct{})
	addr := tcpServer(t, func(c net.Conn) error {
		if err := match(c, []byte{5, 1, 0}); err != nil {
			return err
		}
		_, _ = c.Write([]byte{5, 0})
		if err := match(c, []byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
			return err
		}
		port := relay.LocalAddr().(*net.UDPAddr).Port
		_, err := c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, byte(port >> 8), byte(port)})
		if err != nil {
			return err
		}
		select {
		case <-shutdown:
			return nil
		case <-time.After(3 * time.Second):
			return errors.New("UDP relay timeout")
		}
	})
	p, err := newProxy(TransportConfig{Type: "socks5", URL: "socks5://" + addr})
	if err != nil {
		t.Fatal(err)
	}
	pc, err := p.ListenPacket(t.Context(), "udp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	_ = pc.SetDeadline(time.Now().Add(2 * time.Second))
	_ = relay.SetDeadline(time.Now().Add(2 * time.Second))
	for _, str := range []string{"203.0.113.1:1234", "[2001:db8::1]:6881"} {
		ap := netip.MustParseAddrPort(str)
		if n, err := pc.WriteTo([]byte("abc"), net.UDPAddrFromAddrPort(ap)); err != nil || n != 3 {
			t.Fatalf("write %d, %v", n, err)
		}
		buf := make([]byte, 256)
		n, src, err := relay.ReadFromUDP(buf)
		if err != nil {
			t.Fatal(err)
		}
		expected := appendAddress([]byte{0, 0, 0}, ap)
		if !slices.Equal(buf[:n], append(expected, "abc"...)) {
			t.Fatalf("relay envelope %x", buf[:n])
		}
		buf[2] = 1 // fragmented datagram is ignored
		_, _ = relay.WriteToUDP(buf[:n], src)
		buf[2] = 0
		_, _ = relay.WriteToUDP(buf[:n], src)
		n, peer, err := pc.ReadFrom(buf)
		if err != nil || peer.String() != str || string(buf[:n]) != "abc" {
			t.Fatalf("reply %v, %v", peer, err)
		}
	}
	close(shutdown)
	if _, _, err = pc.ReadFrom(make([]byte, 20)); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("control close did not invalidate UDP: %v", err)
	}
	if _, err = pc.WriteTo([]byte("must fail"), relay.LocalAddr()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("association loss unexpectedly permitted sending: %v", err)
	}
}

func TestTunnelDNS(t *testing.T) {
	server := netip.MustParseAddrPort("192.0.2.1:53")
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != server.String() || network != "tcp" {
			return nil, errors.New("wrong resolver endpoint")
		}
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			lenbuf := make([]byte, 2)
			if _, err := io.ReadFull(b, lenbuf); err != nil {
				return
			}
			body := make([]byte, binary.BigEndian.Uint16(lenbuf))
			if _, err := io.ReadFull(b, body); err != nil {
				return
			}
			var m dnsmessage.Message
			if err := m.Unpack(body); err != nil || len(m.Questions) != 1 {
				return
			}
			q := m.Questions[0]
			if q.Name.String() != "example.invalid." {
				return
			}
			m.Response = true
			if q.Type == dnsmessage.TypeA {
				m.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET}, Body: &dnsmessage.AResource{A: [4]byte{198, 51, 100, 2}}}}
			}
			out, err := m.AppendPack(lenbuf)
			if err != nil {
				return
			}
			binary.BigEndian.PutUint16(out, uint16(len(out)-2))
			_, _ = b.Write(out)
		}()
		return a, nil
	}
	ips, err := lookup(t.Context(), "example.invalid", []netip.AddrPort{server}, dial)
	if err != nil || len(ips) != 1 || ips[0].String() != "198.51.100.2" {
		t.Fatalf("DNS %v, %v", ips, err)
	}
}
