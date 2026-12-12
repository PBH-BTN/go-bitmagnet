package i2p

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"time"

	"magnetharvester/internal/metainfo/bencode"
)

// I2P replies use protocol 18 and arrive without an authenticated source.
// Match both a fresh nonce and the node ID prefix derived from the Destination
// and its signed query port. Never send these contacts to the public DHT.
type dhtSession struct {
	udp   *net.UDPConn
	relay *net.UDPAddr
	sid   string
	id    [20]byte
	port  int
}

func securePrefix(dest []byte, port int) [6]byte {
	h := sha256.Sum256(dest)
	prefix := [6]byte(h[:6])
	binary.BigEndian.PutUint16(prefix[4:], binary.BigEndian.Uint16(prefix[4:])^uint16(port))
	return prefix
}

func (s *session) startDHT(id string) (*dhtSession, error) {
	b := s.control
	local := b.LocalAddr().(*net.TCPAddr).IP
	udp, err := net.ListenUDP("udp", &net.UDPAddr{IP: local})
	if err != nil {
		return nil, err
	}
	host := local.String()
	if s.cfg.SAM.CallbackHost != "" {
		host = s.cfg.SAM.CallbackHost
	}
	relay := &net.UDPAddr{IP: b.RemoteAddr().(*net.TCPAddr).IP, Port: s.cfg.SAM.UDPPort}
	port := s.cfg.DHT.Port
	d := &dhtSession{udp: udp, relay: relay, sid: id + "q", port: port}
	prefix := securePrefix(destination(s.dest), port)
	copy(d.id[:], prefix[:])
	rand.Read(d.id[6:])
	// Signed queries and unsigned replies are multiplexed on one UDP callback
	// socket. Signed inbound messages have a SAM header and are not responses.
	for i, kind := range []string{"DATAGRAM", "RAW"} {
		sub := d.sid
		if i == 1 {
			sub = id + "r"
		}
		cmd := fmt.Sprintf("SESSION ADD STYLE=%s ID=%s HOST=%s PORT=%d FROM_PORT=%d LISTEN_PORT=%d",
			kind, sub, host, udp.LocalAddr().(*net.UDPAddr).Port, port+i, port+i)
		if _, err := b.command(cmd, "SESSION STATUS"); err != nil {
			udp.Close()
			return nil, err
		}
	}
	return d, nil
}

func (s *session) query(ctx context.Context, addr string, key []byte) (bencode.Dict, error) {
	host, port, ok := hostPort(addr)
	if !ok || port == 65535 {
		return nil, errors.New("invalid I2P DHT node")
	}
	b, err := hello(ctx, s.cfg.SAM, false)
	if err != nil {
		return nil, err
	}
	dest, err := lookup(b, host)
	b.Close()
	if err != nil {
		return nil, err
	}
	d := s.dht
	var tx [12]byte
	rand.Read(tx[:])
	q := bencode.Encode(bencode.Dict{"q": "get_peers", "y": "q", "t": tx[:], "a": bencode.Dict{"id": d.id[:], "info_hash": key[:20]}})
	header := fmt.Sprintf("3.0 %s %s FROM_PORT=%d TO_PORT=%d\n", d.sid, dest, d.port, port)
	deadline := time.Now().Add(12 * time.Second)
	if t, ok := ctx.Deadline(); ok && t.Before(deadline) {
		deadline = t
	}
	d.udp.SetDeadline(deadline)
	if _, err = d.udp.WriteToUDP(append([]byte(header), q...), d.relay); err != nil {
		return nil, err
	}
	expect := securePrefix(destination(dest), port)
	var buf [16384]byte
	for ctx.Err() == nil {
		n, from, err := d.udp.ReadFromUDP(buf[:])
		if err != nil {
			return nil, err
		}
		if !from.IP.Equal(d.relay.IP) || n == 0 || buf[0] != 'd' {
			continue
		}
		msg, tail, err := bencode.Message(buf[:n])
		if err != nil || len(tail) != 0 || !bytes.Equal(msg.Bytes("t"), tx[:]) {
			continue
		}
		if string(msg.Bytes("y")) == "e" {
			return nil, errors.New("I2P query denied")
		}
		r := msg.Dict("r")
		if string(msg.Bytes("y")) == "r" && len(r.Bytes("id")) == 20 && bytes.HasPrefix(r.Bytes("id"), expect[:]) {
			return r, nil
		}
	}
	return nil, ctx.Err()
}

// lookupPeers performs a bounded BEP 5 lookup using the I2P compact
// 54-byte node and 32-byte peer layouts. Each SAM session serializes queries.
func (s *session) lookupPeers(ctx context.Context, key []byte) []string {
	nodes := append([]string(nil), s.cfg.DHT.BootstrapNodes...)
	tried := make(map[string]bool)
	for len(nodes) > 0 && len(tried) < 6 && ctx.Err() == nil {
		addr := nodes[0]
		nodes = nodes[1:]
		if tried[addr] {
			continue
		}
		tried[addr] = true
		resp, err := s.query(ctx, addr, key)
		if err != nil {
			continue
		}
		var peers []string
		values, _ := resp["values"].([]any)
		for _, v := range values {
			hash, _ := v.([]byte)
			if len(hash) == 32 {
				peers = append(peers, base32Name(hash))
			}
		}
		if len(peers) != 0 {
			return peers
		}
		compact := resp.Bytes("nodes")
		if len(compact)%54 != 0 {
			continue
		}
		for len(compact) >= 54 && len(nodes) < 64 {
			port := binary.BigEndian.Uint16(compact[52:54])
			hash := compact[20:52]
			if bytes.Equal(compact[:4], hash[:4]) && binary.BigEndian.Uint16(compact[4:6]) == binary.BigEndian.Uint16(hash[4:6])^port && port > 0 && port < 65535 {
				nodes = append(nodes, fmt.Sprintf("%s:%d", base32Name(hash), port))
			}
			compact = compact[54:]
		}
	}
	return nil
}
