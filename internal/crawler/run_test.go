package crawler

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"magnetharvester/internal/metainfo/bencode"
	"magnetharvester/internal/model"
)

type local struct{ peer string }

func (l local) LookupIP(_ context.Context, host string) ([]netip.Addr, error) {
	if host != "seed.invalid" {
		return nil, errors.New("unexpected lookup")
	}
	return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
}
func (l local) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if addr != l.peer {
		return nil, fmt.Errorf("unexpected peer %s", addr)
	}
	return (&net.Dialer{}).DialContext(ctx, network, addr)
}
func (l local) ListenPacket(ctx context.Context, network, _ string) (net.PacketConn, error) {
	return (&net.ListenConfig{}).ListenPacket(ctx, network, "127.0.0.1:0")
}

func servePeer(conn net.Conn, raw []byte) error {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	var hs [68]byte
	if _, err := io.ReadFull(conn, hs[:]); err != nil {
		return err
	}
	if _, err := conn.Write(hs[:]); err != nil {
		return err
	}
	if _, _, err := readExtended(conn, 0, nil); err != nil {
		return err
	}
	if err := sendExtended(conn, 0, bencode.Dict{"m": bencode.Dict{"ut_metadata": 7}, "metadata_size": len(raw)}); err != nil {
		return err
	}
	for i := range 2 {
		d, _, err := readExtended(conn, 7, nil)
		if err != nil || d["piece"] != int64(i) {
			return errors.New("bad piece request")
		}
	}
	// Short last piece arrives first, followed by a duplicate.
	for _, i := range []int{1, 1, 0} {
		frame := append([]byte{0, 0, 0, 0, 20, 1}, bencode.Encode(bencode.Dict{"piece": i, "msg_type": 1, "total_size": len(raw)})...)
		frame = append(frame, raw[i*pieceBytes:min((i+1)*pieceBytes, len(raw))]...)
		binary.BigEndian.PutUint32(frame, uint32(len(frame)-4))
		if _, err := conn.Write(frame); err != nil {
			return err
		}
	}
	return nil
}

func TestSampleToMetadata(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	udp, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	tcp, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	raw := bencode.Encode(bencode.Dict{"name": "offline", "length": 20, "piece length": 16384, "pieces": make([]byte, 20), "extra": make([]byte, pieceBytes)})
	hash := sha1.Sum(raw)
	key := hex.EncodeToString(hash[:])
	served := make(chan error, 1)
	go func() {
		c, e := tcp.Accept()
		if e != nil {
			served <- e
			return
		}
		served <- servePeer(c, raw)
	}()
	port := tcp.Addr().(*net.TCPAddr).Port
	peer := binary.BigEndian.AppendUint16([]byte{127, 0, 0, 1}, uint16(port))
	go func() {
		var buf [2048]byte
		for {
			n, from, e := udp.ReadFrom(buf[:])
			if e != nil {
				return
			}
			q, _, e := bencode.Message(buf[:n])
			if e != nil {
				continue
			}
			resp := bencode.Dict{"id": bytes.Repeat([]byte{1}, 20)}
			switch string(q.Bytes("q")) {
			case "find_node":
				resp["nodes"] = ""
			case "sample_infohashes":
				resp["samples"] = hash[:]
				resp["interval"] = 600
				resp["num"] = 1
			case "get_peers":
				if !bytes.Equal(q.Dict("a").Bytes("info_hash"), hash[:]) {
					continue
				}
				if q.Dict("a")["scrape"] == int64(1) {
					bf := make([]byte, 256)
					bf[0] = 3
					resp["BFsd"] = bf
					resp["BFpe"] = make([]byte, 256)
				} else {
					resp["values"] = []any{peer}
				}
			default:
				continue
			}
			if _, err := udp.WriteTo(bencode.Encode(bencode.Dict{"t": q.Bytes("t"), "r": resp, "y": "r"}), from); err != nil {
				return
			}
		}
	}()
	cfg := DefaultConfig()
	cfg.AllowLoopback = true
	cfg.BootstrapNodes = []string{fmt.Sprintf("seed.invalid:%d", udp.LocalAddr().(*net.UDPAddr).Port)}
	cfg.MetadataWorkers = 2
	cfg.QueriesPerSecond = 100
	tr := local{peer: tcp.Addr().String()}
	saved := make(chan model.Torrent, 1)
	scraped := make(chan [2]uint32, 1)
	failed := make(chan string, 1)
	h := Hooks{
		Claim:  func(s string) bool { return s == key },
		Fail:   func(s string) { failed <- s },
		Store:  func(ctx context.Context, hash string, value model.Torrent) error { saved <- value; return nil },
		Scrape: func(s string, a, b uint32) { scraped <- [2]uint32{a, b} },
	}
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg, tr, tr, h) }()
	select {
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case s := <-failed:
		t.Fatal("request failed", s)
	case got := <-scraped:
		if got != [2]uint32{1, 0} {
			t.Fatalf("unexpected scrape: %+v", got)
		}
	}
	if err = <-served; err != nil {
		t.Fatal(err)
	}
	got := <-saved
	if got.Name != "offline" || got.V1 != key || got.TotalSize != 20 || got.Source != "dht" {
		t.Fatal(got)
	}
	cancel()
	select {
	case err = <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("workers failed to exit")
	}
}

func TestBasicWirePaths(t *testing.T) {
	raw := bencode.Encode(bencode.Dict{
		"name": "sample.mkv", "length": 20, "private": 1,
		"piece length": 16384, "pieces": make([]byte, 20), "extra": make([]byte, pieceBytes),
	})
	key := sha1.Sum(raw)
	for _, scope := range []string{"public", "i2p"} {
		t.Run(scope, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Basic = true
			a, b := net.Pipe()
			defer a.Close()
			done := make(chan error, 1)
			go func() { done <- servePeer(b, raw) }()
			var got model.Torrent
			var err error
			if scope == "i2p" {
				got, _, err = cfg.FetchI2PInfo(t.Context(), a, key[:])
			} else {
				got, err = fetch(t.Context(), a, key[:], cfg, nil, nil)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if got.Scope != scope || !got.Private || got.Category != "" || got.FileCount != 0 || got.Files != nil || got.Name != "sample.mkv" || got.TotalSize != 20 || got.V1 != hex.EncodeToString(key[:]) {
				t.Fatalf("unexpected basic metadata %+v", got)
			}
		})
	}
}

func TestReferralPolicy(t *testing.T) {
	c := DefaultConfig()
	c.IPv6 = true
	for _, s := range []string{"127.0.0.1:12", "[::1]:80", "[::ffff:127.0.0.1]:80", "100.64.0.1:80", "169.254.169.254:80", "[fd00::123]:9000", "10.0.0.1:22", "1.1.1.1:0"} {
		if c.allowed(netip.MustParseAddrPort(s)) {
			t.Errorf("accepted %s", s)
		}
	}
	if !c.allowed(netip.MustParseAddrPort("1.1.1.1:6881")) {
		t.Fatal("rejected public endpoint")
	}
}

func TestMetadataBudgetCancellation(t *testing.T) {
	b := byteBudget{available: 100}
	if err := b.acquire(t.Context(), 90); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(b.acquire(ctx, 20), context.Canceled) {
		t.Fatal("budget did not cancel")
	}
	b.release(90)
	if b.available != 100 {
		t.Fatal("reservation leaked")
	}
}

// BEP 33's 1,256-address reference population has estimate 1224.9308.
func TestScrapeEstimate(t *testing.T) {
	filter := make([]byte, 256)
	for _, addresses := range []struct {
		start string
		count int
	}{{"192.0.2.0", 256}, {"2001:db8::", 1000}} {
		ip := netip.MustParseAddr(addresses.start)
		for range addresses.count {
			sum := sha1.Sum(ip.AsSlice())
			for _, offset := range []int{0, 2} {
				n := binary.LittleEndian.Uint16(sum[offset:]) % 2048
				filter[n/8] |= 1 << (n % 8)
			}
			ip = ip.Next()
		}
	}
	if count, ok := estimate(filter); !ok || count != 1225 {
		t.Fatalf("estimate %d, valid %v", count, ok)
	}
	for _, invalid := range [][]byte{nil, bytes.Repeat([]byte{255}, 256)} {
		if _, ok := estimate(invalid); ok {
			t.Fatal("accepted a missing or saturated scrape")
		}
	}
}

func TestSampleInterval(t *testing.T) {
	var table routingTable
	addr := netip.MustParseAddrPort("192.0.2.1:6881")
	table.add(addr, [20]byte{}, 1)
	table.finish(addr, "find_node", bencode.Dict{"id": make([]byte, 20)})
	table.finish(addr, "sample_infohashes", bencode.Dict{"interval": int64(21600), "samples": make([]byte, 20)})
	if _, method := table.reserve(time.Now().Add(2*time.Minute), true); method != "" {
		t.Fatal("resampled before BEP 51 interval")
	}
}
