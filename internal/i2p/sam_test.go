package i2p

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"magnetharvester/internal/crawler"
	"magnetharvester/internal/metainfo/bencode"
	"magnetharvester/internal/model"
)

// The fixture deliberately uses only loopback SAM TCP and UDP. All .i2p
// addresses are resolved by the mock, with no host DNS or Internet access.
type mockSAM struct {
	control                                                          chan net.Conn
	cfg                                                              Config
	listener                                                         net.Listener
	pub, priv                                                        string
	raw                                                              []byte
	created, primary, streams, signed, rawSessions, started, stopped atomic.Int32
}

func newMock(t *testing.T, private bool) *mockSAM {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	m := &mockSAM{cfg: DefaultConfig(), listener: l, pub: i2p64.EncodeToString(make([]byte, 387)), priv: i2p64.EncodeToString(make([]byte, 663))}
	m.control = make(chan net.Conn, 4)
	info := bencode.Dict{"name": "demo.iso", "pieces": make([]byte, 20), "length": 999, "piece length": 16384}
	if private {
		info["private"] = 1
	}
	m.raw = bencode.Encode(info)
	m.cfg.Enabled = true
	m.cfg.IdentityFile = filepath.Join(t.TempDir(), "ident", "key")
	m.cfg.SAM.Address = l.Addr().String()
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			wg.Go(func() { m.handle(t, c) })
		}
	})
	t.Cleanup(func() { l.Close(); wg.Wait() })
	return m
}

func (m *mockSAM) handle(t *testing.T, c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	r := bufio.NewReader(c)
	var host string
	for {
		cmd, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd = strings.TrimSpace(cmd)
		prefix := func(s string) bool { return strings.HasPrefix(cmd, s) }
		switch {
		case prefix("HELLO VERSION"):
			io.WriteString(c, "HELLO REPLY RESULT=OK VERSION=3.3\n")
		case prefix("DEST GENERATE"):
			m.created.Add(1)
			fmt.Fprintf(c, "DEST REPLY PRIV=%s PUB=%s\n", m.priv, m.pub)
		case prefix("SESSION CREATE "):
			m.control <- c
			if !strings.Contains(cmd, "DESTINATION="+m.priv) {
				t.Error("unexpected session identity")
			}
			if strings.Contains(cmd, "STYLE=PRIMARY") {
				m.primary.Add(1)
			}
			io.WriteString(c, "PING check\nSESSION STATUS RESULT=OK\n")
		case cmd == "PONG check":
		case prefix("NAMING LOOKUP NAME="):
			host = strings.TrimPrefix(cmd, "NAMING LOOKUP NAME=")
			if host == "drop.i2p" {
				(<-m.control).Close()
				io.Copy(io.Discard, c)
				return
			}
			if host != "ME" && !strings.HasSuffix(host, ".i2p") {
				t.Error("unexpected hostname")
			}
			fmt.Fprintf(c, "NAMING REPLY RESULT=OK VALUE=%s\n", m.pub)
		case prefix("SESSION ADD STYLE="):
			switch {
			case strings.Contains(cmd, "STYLE=STREAM"):
				m.streams.Add(1)
			case strings.Contains(cmd, "STYLE=DATAGRAM"):
				m.signed.Add(1)
			case strings.Contains(cmd, "STYLE=RAW"):
				m.rawSessions.Add(1)
			default:
				t.Error("unexpected subsession type")
			}
			io.WriteString(c, "SESSION STATUS RESULT=OK\n")
		case prefix("STREAM CONNECT"):
			io.WriteString(c, "STREAM STATUS RESULT=OK\n")
			if host == "tracker.i2p" {
				m.tracker(t, r, c)
			} else {
				m.peer(t, r, c, host == "relay.i2p")
			}
			return
		default:
			t.Error("unexpected SAM command")
			return
		}
	}
}

func (m *mockSAM) tracker(t *testing.T, r *bufio.Reader, w io.Writer) {
	req, err := http.ReadRequest(r)
	if err != nil {
		t.Error(err)
		return
	}
	q := req.URL.Query()
	if q.Get("ip") != m.pub+".i2p" || len(q.Get("info_hash")) != 20 {
		t.Error("invalid I2P announce")
	}
	switch q.Get("event") {
	case "started":
		m.started.Add(1)
	case "stopped":
		m.stopped.Add(1)
	default:
		t.Error("missing announce event")
	}
	body := bencode.Encode(bencode.Dict{"peers": make([]byte, 32)})
	fmt.Fprintf(w, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n", len(body))
	w.Write(body)
}

func (m *mockSAM) peer(t *testing.T, r io.Reader, w io.Writer, pex bool) {
	var hs [68]byte
	if _, err := io.ReadFull(r, hs[:]); err != nil {
		t.Error(err)
		return
	}
	w.Write(hs[:])
	for i := range 2 {
		var n [4]byte
		if _, err := io.ReadFull(r, n[:]); err != nil {
			t.Error(err)
			return
		}
		req := make([]byte, binary.BigEndian.Uint32(n[:]))
		if _, err := io.ReadFull(r, req); err != nil {
			t.Error(err)
			return
		}
		frame := []byte{0, 0, 0, 0, 20, byte(i)}
		if i == 0 {
			if !bytes.Contains(req, []byte("i2p_pex")) {
				t.Error("missing I2P PEX negotiation")
			}
			frame = append(frame, bencode.Encode(bencode.Dict{"m": bencode.Dict{"ut_metadata": 2, "i2p_pex": 7}, "metadata_size": len(m.raw)})...)
		} else if pex {
			exchange := append([]byte{0, 0, 0, 0, 20, 2}, bencode.Encode(bencode.Dict{"added": make([]byte, 32)})...)
			binary.BigEndian.PutUint32(exchange, uint32(len(exchange)-4))
			w.Write(exchange)
			frame = append(frame, bencode.Encode(bencode.Dict{"msg_type": 2, "piece": 0})...)
		} else {
			frame = append(frame, bencode.Encode(bencode.Dict{"piece": 0, "msg_type": 1, "total_size": len(m.raw)})...)
			frame = append(frame, m.raw...)
		}
		binary.BigEndian.PutUint32(frame, uint32(len(frame)-4))
		w.Write(frame)
	}
}

func TestSAMTrackerAndPersistentIdentity(t *testing.T) {
	m := newMock(t, false)
	h := sha1.Sum(m.raw)
	key := hex.EncodeToString(h[:])
	cfg := crawler.DefaultConfig()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	stored := 0
	hooks := crawler.Hooks{
		Claim: func(k string) bool { return k == key },
		Fail:  func(string) { t.Error("I2P metadata request failed") },
		Store: func(_ context.Context, k string, value model.Torrent) error {
			if value.Scope != "i2p" || value.Source != "i2p" || value.V1 != key || k != key {
				t.Error(value)
			}
			stored++
			return nil
		},
	}
	for _, path := range []string{"&tr=" + url.QueryEscape("http://tracker.i2p/announce"), "&x.pe=peer.i2p:6881", "&x.pe=relay.i2p"} {
		ch := make(chan string, 1)
		ch <- "magnet:?xt=urn:btih:" + key + "&tr=http%3A%2F%2Fexample.org%2Fannounce" + path
		close(ch)
		if err := Run(ctx, m.cfg, cfg, hooks, ch); err != nil {
			t.Fatal(err)
		}
	}
	if stored != 3 || m.created.Load() != 1 || m.started.Load() != 1 || m.stopped.Load() != 1 {
		t.Fatal("identity, tracker or storage lifecycle failed")
	}
	raw, err := os.ReadFile(m.cfg.IdentityFile)
	if err != nil || strings.TrimSpace(string(raw)) != m.priv {
		t.Fatal("identity not persisted")
	}
}

func TestSAMI2PDHT(t *testing.T) {
	m := newMock(t, false)
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	m.cfg.SAM.UDPPort = udp.LocalAddr().(*net.UDPAddr).Port
	m.cfg.DHT.Enabled = true
	m.cfg.DHT.BootstrapNodes = []string{"node.i2p:6500"}
	if err = m.cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	s, err := openSession(ctx, m.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	hash := sha1.Sum(m.raw)
	done := make(chan []string, 1)
	go func() { done <- s.lookupPeers(ctx, hash[:]) }()
	udp.SetDeadline(time.Now().Add(3 * time.Second))
	var msg [4096]byte
	n, from, err := udp.ReadFromUDP(msg[:])
	if err != nil {
		t.Fatal(err)
	}
	header, body, ok := bytes.Cut(msg[:n], []byte{'\n'})
	if !ok || !bytes.Contains(header, []byte(" TO_PORT=6500")) {
		t.Fatal("invalid SAM datagram")
	}
	d, _, err := bencode.Message(body)
	if err != nil || !bytes.Equal(d.Dict("a").Bytes("info_hash"), hash[:]) {
		t.Fatal("unexpected DHT query")
	}
	id := make([]byte, 20)
	prefix := securePrefix(destination(m.pub), 6500)
	copy(id, prefix[:])
	response := bencode.Encode(bencode.Dict{"y": "r", "t": d.Bytes("t"), "r": bencode.Dict{"id": id, "values": []any{make([]byte, 32)}}})
	if _, err = udp.WriteToUDP(response, from); err != nil {
		t.Fatal(err)
	}
	peers := <-done
	if len(peers) != 1 || peers[0] != base32Name(make([]byte, 32)) || m.primary.Load() != 1 || m.streams.Load() != 1 || m.signed.Load() != 1 || m.rawSessions.Load() != 1 {
		t.Fatal("SAM DHT session or peers mismatch", peers)
	}
}

func TestScopeIsolation(t *testing.T) {
	hash := strings.Repeat("a", 40)
	m, err := parseMagnet("magnet:?xt=urn:btih:" + hash + "&tr=http://example.org/&x.pe=127.0.0.1:6776")
	if err != nil || len(m.peers)+len(m.trackers) != 0 {
		t.Fatal("accepted non-I2P referral")
	}
	for _, host := range []string{"bad.i2p\nSESSION CREATE", "peer.i2p.org", "127.0.0.1", i2p64.EncodeToString(make([]byte, 663))} {
		if i2pHost(host) {
			t.Fatal("invalid address accepted")
		}
	}
}

func TestSessionLossRequeuesInFlightMagnet(t *testing.T) {
	m := newMock(t, false)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	key := strings.Repeat("a", 40)
	raw := "magnet:?xt=urn:btih:" + key + "&x.pe=drop.i2p"
	ch := make(chan string, 1)
	ch <- raw
	hooks := crawler.Hooks{
		Claim: func(string) bool { return true },
		Fail:  func(string) { t.Error("router interruption treated as a torrent failure") },
		Requeue: func(hash, value string) bool {
			if hash != key || value != raw {
				t.Error("incorrect requeued item")
			}
			ch <- value
			return true
		},
		Store: func(context.Context, string, model.Torrent) error { t.Error("unexpected storage"); return nil },
	}
	err := Run(ctx, m.cfg, crawler.DefaultConfig(), hooks, ch)
	if err == nil || len(ch) != 1 || ctx.Err() != nil {
		t.Fatalf("disconnect did not signal a prompt restart: %v", err)
	}
}

func TestPrivateStopsBeforeTracker(t *testing.T) {
	m := newMock(t, true)
	sum := sha1.Sum(m.raw)
	magnet := "magnet:?xt=urn:btih:" + hex.EncodeToString(sum[:]) + "&x.pe=peer.i2p&tr=http://tracker.i2p/"
	ch := make(chan string, 1)
	ch <- magnet
	close(ch)
	failed := false
	hooks := crawler.Hooks{
		Claim: func(string) bool { return true },
		Fail:  func(string) { failed = true },
		Store: func(context.Context, string, model.Torrent) error { t.Error("private torrent indexed"); return nil },
	}
	if err := Run(t.Context(), m.cfg, crawler.DefaultConfig(), hooks, ch); err != nil {
		t.Fatal(err)
	}
	if !failed || m.started.Load() != 0 {
		t.Error("expected private torrent to terminate all remaining lookups")
	}
}
