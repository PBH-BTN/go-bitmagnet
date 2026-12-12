package crawler

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"

	"magnetharvester/internal/metainfo"
	"magnetharvester/internal/metainfo/bencode"
	"magnetharvester/internal/model"
)

const (
	pieceBytes    = 16 << 10
	window        = 8
	maxFrame      = 256 << 10
	localMetadata = 1
	localI2PPEX   = 2
)

var errProtocol = errors.New("invalid BitTorrent metadata exchange")

// FetchInfo retrieves only the BEP 9 info dictionary over a caller-provided
// stream. No addresses from the handshake are used. The caller closes conn.
func FetchInfo(ctx context.Context, conn net.Conn, target []byte, maxBytes, limit int) (model.Torrent, error) {
	return fetch(ctx, conn, target, Config{MaxMetadataBytes: maxBytes, SaveFilesThreshold: limit}, nil, nil)
}

// FetchI2PInfo enables the I2P-only peer exchange extension. Peers are
// Destination digests, never IP addresses. They are usable only in this swarm.
func FetchI2PInfo(ctx context.Context, conn net.Conn, target []byte, maxBytes, limit int) (model.Torrent, [][32]byte, error) {
	return (Config{MaxMetadataBytes: maxBytes, SaveFilesThreshold: limit}).FetchI2PInfo(ctx, conn, target)
}

// FetchI2PInfo applies the configured parser mode to an I2P-only stream.
func (cfg Config) FetchI2PInfo(ctx context.Context, conn net.Conn, target []byte) (model.Torrent, [][32]byte, error) {
	var peers [][32]byte
	t, err := fetch(ctx, conn, target, cfg, nil, &peers)
	if err == nil {
		t.Scope, t.Source = "i2p", "i2p"
		return t, nil, nil
	}
	return t, peers, err
}

func fetch(ctx context.Context, conn net.Conn, target []byte, cfg Config, budget *byteBudget, peers *[][32]byte) (model.Torrent, error) {
	var zero model.Torrent
	if len(target) != 20 && len(target) != 32 {
		return zero, errProtocol
	}
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return zero, err
		}
	}
	cancel := context.AfterFunc(ctx, func() { conn.Close() })
	defer cancel()
	var hello [68]byte
	copy(hello[:], "\x13BitTorrent protocol")
	hello[25] = 0x10 // BEP 10
	copy(hello[28:48], target[:20])
	if _, err := rand.Read(hello[48:]); err != nil {
		return zero, err
	}
	if _, err := conn.Write(hello[:]); err != nil {
		return zero, err
	}
	var response [68]byte
	if _, err := io.ReadFull(conn, response[:]); err != nil {
		return zero, err
	}
	if !bytes.Equal(response[:20], hello[:20]) || response[25]&0x10 == 0 || !bytes.Equal(response[28:48], target[:20]) {
		return zero, errProtocol
	}
	extensions := bencode.Dict{"ut_metadata": localMetadata}
	if peers != nil {
		extensions["i2p_pex"] = localI2PPEX
	}
	if err := sendExtended(conn, 0, bencode.Dict{"m": extensions}); err != nil {
		return zero, err
	}
	hs, extra, err := readExtended(conn, 0, nil)
	if err != nil {
		return zero, err
	}
	size, ok := hs.Int("metadata_size")
	remote, negotiated := hs.Dict("m").Int("ut_metadata")
	if pex, _ := hs.Dict("m").Int("i2p_pex"); pex < 1 || pex > 255 {
		peers = nil
	}
	if len(extra) != 0 || !ok || !negotiated || size <= 0 || size > int64(cfg.MaxMetadataBytes) || size > 64<<20 || remote <= 0 || remote > 255 {
		return zero, fmt.Errorf("%w: invalid handshake or metadata size", errProtocol)
	}
	if budget != nil {
		if err := budget.acquire(ctx, int(size)); err != nil {
			return zero, err
		}
		defer budget.release(int(size))
	}
	n := (int(size) + pieceBytes - 1) / pieceBytes
	raw := make([]byte, int(size))
	seen := make([]bool, n)
	requested, received, skipped := 0, 0, 0
	for received < n {
		for requested < n && requested-received < window {
			if err := sendExtended(conn, byte(remote), bencode.Dict{"msg_type": 0, "piece": requested}); err != nil {
				return zero, err
			}
			requested++
		}
		d, payload, err := readExtended(conn, localMetadata, peers)
		if err != nil {
			return zero, err
		}
		kind, ok := d.Int("msg_type")
		if !ok || kind == 2 {
			return zero, fmt.Errorf("%w: metadata request rejected", errProtocol)
		}
		skipped++
		if skipped > 32 {
			return zero, errProtocol
		}
		if kind != 1 {
			continue
		}
		idx, valid := d.Int("piece")
		total, hasTotal := d.Int("total_size")
		if !valid || idx < 0 || idx >= int64(requested) || !hasTotal || total != size {
			return zero, errProtocol
		}
		start := int(idx) * pieceBytes
		if len(payload) != min(pieceBytes, len(raw)-start) {
			return zero, errProtocol
		}
		if seen[idx] {
			if !bytes.Equal(raw[start:start+len(payload)], payload) {
				return zero, errProtocol
			}
			continue
		}
		copy(raw[start:], payload)
		seen[idx] = true
		received++
		skipped = 0
	}
	if cfg.Basic {
		return metainfo.ParseBasicInfo(raw, target)
	}
	return metainfo.ParseInfo(raw, target, cfg.SaveFilesThreshold)
}

func sendExtended(w io.Writer, id byte, d bencode.Dict) error {
	frame := append([]byte{0, 0, 0, 0, 20, id}, bencode.Encode(d)...)
	binary.BigEndian.PutUint32(frame, uint32(len(frame)-4))
	n, err := w.Write(frame)
	if err == nil && n != len(frame) {
		return io.ErrShortWrite
	}
	return err
}

func readExtended(r io.Reader, id byte, peers *[][32]byte) (bencode.Dict, []byte, error) {
	var header [4]byte
	for range 64 {
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return nil, nil, err
		}
		n := binary.BigEndian.Uint32(header[:])
		if n > maxFrame {
			return nil, nil, errProtocol
		}
		if n == 0 {
			continue
		}
		frame := make([]byte, n)
		if _, err := io.ReadFull(r, frame); err != nil {
			return nil, nil, err
		}
		if len(frame) < 2 || frame[0] != 20 {
			continue
		}
		if frame[1] == id {
			return bencode.Message(frame[2:])
		}
		if peers != nil && frame[1] == localI2PPEX {
			d, rest, e := bencode.Message(frame[2:])
			added := d.Bytes("added")
			if e != nil || len(rest) != 0 || len(added)%32 != 0 {
				continue
			}
			for len(added) > 0 && len(*peers) < 8 {
				*peers = append(*peers, [32]byte(added[:32]))
				added = added[32:]
			}
		}
	}
	return nil, nil, errProtocol
}

// byteBudget bounds allocated metadata across all concurrently open streams.
// Waiting for space is included in the same deadline as the peer handshake.
type byteBudget struct {
	mu        sync.Mutex
	available int
	wake      chan struct{}
}

func (b *byteBudget) acquire(ctx context.Context, n int) error {
	for {
		b.mu.Lock()
		if n <= b.available {
			b.available -= n
			b.mu.Unlock()
			return nil
		}
		if b.wake == nil {
			b.wake = make(chan struct{})
		}
		ch := b.wake
		b.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ch:
		}
	}
}
func (b *byteBudget) release(n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.available += n
	if b.wake != nil {
		close(b.wake)
		b.wake = nil
	}
}
