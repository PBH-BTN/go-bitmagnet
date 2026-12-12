package i2p

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// SAM commands and peer stream data share a TCP connection. Preserve bytes
// read ahead by the line parser when switching to binary mode.
type bridge struct {
	net.Conn
	reader  *bufio.Reader
	stop    func() bool
	version string
}

func (b *bridge) Read(p []byte) (int, error) { return b.reader.Read(p) }
func (b *bridge) Close() error               { b.stop(); return b.Conn.Close() }

func (b *bridge) line() (string, error) {
	for {
		line, err := b.reader.ReadSlice('\n')
		if err != nil {
			return "", err
		}
		text := strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r")
		if text == "PING" || strings.HasPrefix(text, "PING ") {
			if _, err := io.WriteString(b, "PONG"+text[4:]+"\n"); err != nil {
				return "", err
			}
			continue
		}
		return text, nil
	}
}

// Never include a raw SAM line in errors. SESSION STATUS may contain the
// private Destination key.
func (b *bridge) command(cmd, expected string) (map[string]string, error) {
	if strings.ContainsAny(cmd, "\r\n") {
		return nil, errors.New("invalid SAM command")
	}
	if _, err := io.WriteString(b, cmd+"\n"); err != nil {
		return nil, err
	}
	text, err := b.line()
	if err != nil {
		return nil, err
	}
	tail, ok := strings.CutPrefix(text, expected+" ")
	if !ok {
		return nil, fmt.Errorf("expected SAM %s", expected)
	}
	fields := make(map[string]string)
	for _, f := range strings.Fields(tail) {
		key, value, ok := strings.Cut(f, "=")
		if !ok || key == "MESSAGE" {
			break
		}
		fields[key] = value
	}
	if expected != "DEST REPLY" && fields["RESULT"] != "OK" {
		return nil, fmt.Errorf("SAM %s failed", expected)
	}
	return fields, nil
}

func hello(ctx context.Context, cfg SAMConfig, primary bool) (*bridge, error) {
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", cfg.Address)
	if err != nil {
		return nil, err
	}
	b := &bridge{Conn: conn, reader: bufio.NewReaderSize(conn, 16384), stop: context.AfterFunc(ctx, func() { conn.Close() })}
	deadline := time.Now().Add(2 * time.Minute)
	if dt, ok := ctx.Deadline(); ok && dt.Before(deadline) {
		deadline = dt
	}
	b.SetDeadline(deadline)
	minVersion := "3.1"
	if primary {
		minVersion = "3.3"
	}
	reply, err := b.command("HELLO VERSION MIN="+minVersion+" MAX=3.3", "HELLO REPLY")
	if err != nil {
		b.Close()
		return nil, err
	}
	b.version = reply["VERSION"]
	if (primary && b.version != "3.3") || (b.version != "3.1" && b.version != "3.2" && b.version != "3.3") {
		b.Close()
		return nil, fmt.Errorf("SAM version %s or later required", minVersion)
	}
	return b, nil
}

func getIdentity(b *bridge, path string) (string, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		value := strings.TrimSpace(string(data))
		if len(keyBytes(value)) < 663 {
			return "", errors.New("invalid I2P identity file")
		}
		return value, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	pair, err := b.command("DEST GENERATE SIGNATURE_TYPE=7", "DEST REPLY")
	if err != nil {
		return "", err
	}
	value := pair["PRIV"]
	if len(keyBytes(value)) < 663 {
		return "", errors.New("invalid SAM identity")
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	_, err = io.WriteString(file, value+"\n")
	if err == nil {
		err = file.Sync()
	}
	return value, errors.Join(err, file.Close())
}

type session struct {
	control  *bridge
	cfg      Config
	dest     string
	streamID string
	dht      *dhtSession
}

func openSession(ctx context.Context, cfg Config) (s *session, err error) {
	b, err := hello(ctx, cfg.SAM, cfg.DHT.Enabled)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			b.Close()
		}
	}()
	key, err := getIdentity(b, cfg.IdentityFile)
	if err != nil {
		return nil, err
	}
	var nonce [12]byte
	rand.Read(nonce[:])
	id := "mh" + hex.EncodeToString(nonce[:])
	style := "STREAM"
	if cfg.DHT.Enabled {
		style = "PRIMARY"
	}
	if _, err = b.command("SESSION CREATE STYLE="+style+" ID="+id+" DESTINATION="+key+" inbound.quantity=3 outbound.quantity=3 i2cp.leaseSetEncType=4,0", "SESSION STATUS"); err != nil {
		return nil, err
	}
	me, err := b.command("NAMING LOOKUP NAME=ME", "NAMING REPLY")
	if err != nil {
		return nil, err
	}
	if destination(me["VALUE"]) == nil {
		return nil, errors.New("invalid SAM public Destination")
	}
	s = &session{control: b, cfg: cfg, dest: me["VALUE"], streamID: id}
	if cfg.DHT.Enabled {
		s.streamID = id + "s"
		if _, err = b.command("SESSION ADD STYLE=STREAM ID="+s.streamID, "SESSION STATUS"); err != nil {
			return nil, err
		}
		if s.dht, err = s.startDHT(id); err != nil {
			return nil, err
		}
	}
	b.SetDeadline(time.Time{})
	return s, nil
}

func (s *session) Close() {
	if s.dht != nil {
		s.dht.udp.Close()
	}
	s.control.Close()
}

func lookup(b *bridge, host string) (string, error) {
	if raw := strings.TrimSuffix(host, ".i2p"); destination(raw) != nil {
		return raw, nil
	}
	if !i2pHost(host) {
		return "", errors.New("refusing non-I2P address")
	}
	reply, err := b.command("NAMING LOOKUP NAME="+host, "NAMING REPLY")
	if err != nil {
		return "", err
	}
	if destination(reply["VALUE"]) == nil {
		return "", errors.New("invalid SAM name resolution")
	}
	return reply["VALUE"], nil
}

func (s *session) stream(ctx context.Context, host string, port int) (net.Conn, error) {
	if !i2pHost(host) {
		return nil, errors.New("refusing non-I2P peer")
	}
	b, err := hello(ctx, s.cfg.SAM, false)
	if err != nil {
		return nil, err
	}
	dest, err := lookup(b, host)
	if err != nil {
		b.Close()
		return nil, err
	}
	cmd := "STREAM CONNECT ID=" + s.streamID + " DESTINATION=" + dest + " SILENT=false"
	if port > 0 {
		if b.version == "3.1" {
			b.Close()
			return nil, errors.New("I2P target port requires SAM 3.2")
		}
		cmd += fmt.Sprintf(" TO_PORT=%d", port)
	}
	if _, err = b.command(cmd, "STREAM STATUS"); err != nil {
		b.Close()
		return nil, err
	}
	return b, nil
}
