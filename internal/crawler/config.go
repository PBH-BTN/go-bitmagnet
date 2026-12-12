// Package crawler implements a read-only BEP 5/51 indexer. Every socket and
// DNS lookup is supplied by the caller so crawling never changes host routing.
package crawler

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"

	"magnetharvester/internal/model"
)

type Transport interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
	ListenPacket(ctx context.Context, network, address string) (net.PacketConn, error)
	LookupIP(ctx context.Context, host string) ([]netip.Addr, error)
}

type Config struct {
	Basic                 bool     `yaml:"-"`
	Enabled               bool     `yaml:"enabled"`
	IPv4                  bool     `yaml:"ipv4"`
	IPv6                  bool     `yaml:"ipv6"`
	BEP51                 bool     `yaml:"bep51"`
	BootstrapNodes        []string `yaml:"bootstrap_nodes"`
	MetadataWorkers       int      `yaml:"metadata_workers"`
	MetadataTimeoutMS     int      `yaml:"metadata_timeout_ms"`
	MaxMetadataBytes      int      `yaml:"max_metadata_bytes"`
	MetadataInflightBytes int      `yaml:"metadata_inflight_bytes"`
	SaveFilesThreshold    int      `yaml:"save_files_threshold"`
	RescrapeIntervalHours int      `yaml:"rescrape_interval_hours"`
	QueryTimeoutMS        int      `yaml:"query_timeout_ms"`
	QueriesPerSecond      int      `yaml:"queries_per_second"`
	MaxNodes              int      `yaml:"max_nodes"`
	AllowLoopback         bool     `yaml:"allow_loopback"`
}

func DefaultConfig() Config {
	return Config{
		Enabled: true, IPv4: true, BEP51: true,
		BootstrapNodes:  []string{"router.bittorrent.com:6881", "router.utorrent.com:6881", "dht.transmissionbt.com:6881", "dht.libtorrent.org:25401"},
		MetadataWorkers: 128, MetadataTimeoutMS: 15000, MaxMetadataBytes: 16 << 20, MetadataInflightBytes: 128 << 20,
		SaveFilesThreshold: 100, RescrapeIntervalHours: 720, QueryTimeoutMS: 4000, QueriesPerSecond: 32, MaxNodes: 4096,
	}
}

func (c Config) Validate() error {
	if c.SaveFilesThreshold < 0 || c.SaveFilesThreshold > 250000 || c.MaxMetadataBytes < 1 || c.MaxMetadataBytes > 64<<20 {
		return errors.New("invalid crawler file or metadata limits")
	}
	if !c.Enabled {
		return nil
	}
	if !c.IPv4 && !c.IPv6 {
		return errors.New("enable at least one DHT address family")
	}
	if c.MetadataWorkers < 1 || c.MetadataWorkers > 4096 || c.MetadataInflightBytes < c.MaxMetadataBytes ||
		c.MetadataTimeoutMS <= 0 || c.MetadataTimeoutMS > 600000 || c.QueryTimeoutMS <= 0 || c.QueryTimeoutMS > 600000 ||
		c.RescrapeIntervalHours < 0 || c.RescrapeIntervalHours > 876000 || c.MaxNodes < 1 || c.MaxNodes > 1_000_000 ||
		c.QueriesPerSecond < 1 || c.QueriesPerSecond > 10000 {
		return errors.New("invalid crawler resource limits or timeouts")
	}
	if len(c.BootstrapNodes) == 0 || len(c.BootstrapNodes) > 128 {
		return errors.New("expected 1 to 128 DHT bootstrap nodes")
	}
	for _, s := range c.BootstrapNodes {
		host, port, err := net.SplitHostPort(s)
		n, e := strconv.ParseUint(port, 10, 16)
		if err != nil || host == "" || n == 0 || e != nil {
			return fmt.Errorf("invalid bootstrap address %q", s)
		}
	}
	return nil
}

// Hooks may be called concurrently. Each accepted Claim is followed either by
// a successful Store or by Fail. Seeds are hex digests, never peer addresses.
type Hooks struct {
	Claim      func(hash string) bool
	Fail       func(hash string)
	Store      func(ctx context.Context, hash string, t model.Torrent) error
	Seeds      <-chan string
	NeedScrape func(hash string) bool
	Scrape     func(hash string, seeders, leechers uint32)
	// Requeue releases a claim and defers a magnet interrupted by a SAM disconnect.
	Requeue func(hash, magnet string) bool
}
