package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/bcrypt"
	"magnetharvester/internal/classifier"
	"magnetharvester/internal/config"
	"magnetharvester/internal/crawler"
	"magnetharvester/internal/httpapi"
	"magnetharvester/internal/i2p"
	"magnetharvester/internal/ingest"
	"magnetharvester/internal/model"
	"magnetharvester/internal/network"
	"magnetharvester/internal/storage/clickhouse"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := execute(ctx, os.Args[1:]); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("magnet-harvester", "error", err)
		os.Exit(1)
	}
}
func execute(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("magnet-harvester", flag.ContinueOnError)
	file := fs.String("config", "", "configuration file (default ./config.yml if present)")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), `Usage: magnet-harvester [-config path] [command]
  run                         Start configured workers and HTTP interface
  worker list                 List worker keys
  worker run --keys=http_server,queue_server,dht_crawler,i2p
                              Start selected configured workers
  config check | config show [--format yaml|json|table]
                              Validate or print redacted settings
  migrate | repair-aliases    Manage ClickHouse schema or rebuild v1 lookup
  process --infoHash HASH [--server URL]
                              Reclassify selected hashes
  reprocess [--scope public|i2p] [--server URL]
                              Queue a batch, use --help for filters
  reprocess public|i2p        Re-run classification locally on one index
  classify NAME               Test local rules without database or network
  password-hash               Read a password from stdin and output a bcrypt hash
  classifier show | classifier schema [--format yaml|json]
                              Print workflow source or structural schema
  network check               Initialize transports and check DHT sockets
  network tailscale login NAME
  network tailscale exits NAME`)
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	a := fs.Args()
	if len(a) == 1 && a[0] == "password-hash" {
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, 128))
		if err != nil {
			return err
		}
		raw = bytes.TrimRight(raw, "\r\n")
		if len(raw) == 0 || len(raw) > 72 {
			return errors.New("expected 1 to 72 bytes on stdin")
		}
		hash, err := bcrypt.GenerateFromPassword(raw, 12)
		if err != nil {
			return err
		}
		fmt.Println(string(hash))
		return nil
	}
	if *file == "" {
		if _, err := os.Stat("config.yml"); !os.IsNotExist(err) {
			*file = "config.yml"
		}
	}
	cfg, err := config.Load(*file)
	if err != nil {
		return err
	}
	if cfg.Mode == "full" {
		// Validate rules and TMDB credentials without establishing a connection.
		opts := ingest.ClassifierOptions(cfg)
		opts.TMDBKey, opts.Client = cfg.Classifier.TMDBKey, &http.Client{Transport: &http.Transport{}}
		engine, e := classifier.New(opts)
		if e != nil {
			return e
		}
		if strings.Join(a, " ") == "classifier show" {
			data, err := engine.SourceYAML()
			if err == nil {
				_, err = os.Stdout.Write(data)
			}
			return err
		}
		if len(a) > 1 && a[0] == "classifier" && (a[1] == "show" || a[1] == "schema") {
			return classifierCommand(engine, a[1:], os.Stdout)
		}
		if len(a) > 1 && a[0] == "classify" {
			d, err := engine.Evaluate(ctx, model.Torrent{Name: strings.Join(a[1:], " "), Scope: "public"})
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(struct {
				model.Media
				Tags   []string `json:"tags,omitempty"`
				Delete bool     `json:"delete,omitempty"`
				Enrich bool     `json:"enrich"`
			}{d.Media, d.Tags, d.Delete, d.Enrich})
		}
	}
	if len(a) > 0 {
		switch a[0] {
		case "process", "reprocess":
			return processingCommand(ctx, cfg, a, os.Stdout)
		case "classifier", "classify":
			if cfg.Mode == "basic" {
				return errors.New("classifier requires full mode")
			}
		case "config":
			if len(a) > 2 && a[1] == "show" {
				return configOutput(cfg, *file, a[2:], os.Stdout)
			}
		case "worker":
			if len(a) > 2 && a[1] == "list" {
				return workerOutput(a[2:], os.Stdout)
			}
		}
	}
	switch strings.Join(a, " ") {
	case "config check":
		fmt.Println("configuration OK")
		return nil
	case "config show":
		b, e := cfg.Show()
		if e == nil {
			_, e = os.Stdout.Write(b)
		}
		return e
	case "migrate":
		return clickhouse.Migrate(ctx, cfg.ClickHouse)
	case "repair-aliases":
		db, e := clickhouse.Open(cfg.ClickHouse)
		if e != nil {
			return e
		}
		defer db.Close()
		return db.RepairAliases(ctx)
	case "network check":
		return checkNetwork(ctx, cfg)
	case "", "run":
		return run(ctx, cfg)
	case "worker list":
		fmt.Println("http_server\nqueue_server\ndht_crawler\ni2p")
		return nil
	}
	if len(a) > 1 && a[0] == "worker" && a[1] == "run" {
		if e := selectWorkers(&cfg, a[2:]); e != nil {
			return e
		}
		return run(ctx, cfg)
	}
	if len(a) == 4 && a[0] == "network" && a[1] == "tailscale" {
		t, ok := cfg.Network.Transports[a[3]]
		if !ok {
			return errors.New("unknown transport")
		}
		return network.TailscaleAdmin(ctx, t, a[2], os.Stdout)
	}
	fs.Usage()
	return errors.New("unknown command")
}

func selectWorkers(c *config.Config, args []string) error {
	fs := flag.NewFlagSet("worker run", flag.ContinueOnError)
	all := fs.Bool("all", false, "run all configured workers")
	enabled := map[string]bool{}
	fs.Func("keys", "comma-separated worker keys", func(keys string) error {
		for key := range strings.SplitSeq(keys, ",") {
			key = strings.TrimSpace(key)
			switch key {
			case "http_server", "queue_server", "dht_crawler", "i2p":
				enabled[key] = true
			default:
				return fmt.Errorf("unknown worker %q", key)
			}
		}
		return nil
	})
	if e := fs.Parse(args); e != nil {
		return e
	}
	if fs.NArg() != 0 || *all == (len(enabled) > 0) {
		return errors.New("provide worker run --all or --keys=...")
	}
	if *all {
		return nil
	}
	if enabled["i2p"] && !c.I2P.Enabled || enabled["dht_crawler"] && !c.Crawler.Enabled {
		return errors.New("selected network worker is disabled by configuration")
	}
	if !enabled["http_server"] {
		c.Server.Listen = ""
	}
	if !enabled["queue_server"] {
		c.DisableJobs = true
		c.Classifier.AutoBackfill = false
		c.Classifier.TMDBKey = ""
	}
	c.Crawler.Enabled = enabled["dht_crawler"]
	c.I2P.Enabled = enabled["i2p"]
	if c.Server.Listen == "" && !c.Crawler.Enabled && !c.I2P.Enabled && (c.Mode == "basic" || c.DisableJobs) {
		return errors.New("no active workers selected")
	}
	return nil
}

func checkNetwork(ctx context.Context, c config.Config) error {
	m, e := network.New(ctx, c.Network)
	if e != nil {
		return e
	}
	defer m.Close()
	for role, name := range c.Network.Routes {
		t, e := m.Route(role)
		if e != nil {
			return e
		}
		if role == "dht" || role == "tracker_udp" {
			for _, family := range []string{"udp4", "udp6"} {
				bind := "0.0.0.0:0"
				if family == "udp6" {
					if !c.Crawler.IPv6 {
						continue
					}
					bind = "[::]:0"
				} else if !c.Crawler.IPv4 {
					continue
				}
				conn, e := t.ListenPacket(ctx, family, bind)
				if e != nil {
					return fmt.Errorf("%s %s: %w", role, family, e)
				}
				conn.Close()
			}
		}
		fmt.Printf("%s via %s initialized\n", role, name)
	}
	fmt.Println("ClickHouse uses native host TCP. Remote reachability has not been probed.")
	return nil
}
func supervise(ctx context.Context, name string, worker func(context.Context) error) {
	for ctx.Err() == nil {
		err := worker(ctx)
		if ctx.Err() != nil {
			return
		}
		slog.Warn("worker stopped, retry in 10s", "worker", name, "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
}

// A recovered batch can be ready before the first migration finishes. Do not
// allow it to bypass the materialized view during first-time schema creation.
type gatedCatalog struct {
	*clickhouse.Client
	ready chan struct{}
}

func (g gatedCatalog) Insert(ctx context.Context, stream string, rows []model.Torrent) error {
	select {
	case <-g.ready:
		return g.Client.Insert(ctx, stream, rows)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func run(parent context.Context, c config.Config) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	db, err := clickhouse.Open(c.ClickHouse)
	if err != nil {
		return err
	}
	defer db.Close()
	m, err := network.New(ctx, c.Network)
	if err != nil {
		return err
	}
	defer m.Close()
	gate := gatedCatalog{db, make(chan struct{})}
	service, err := ingest.Open(c, gate)
	if err != nil {
		return err
	}
	var workers sync.WaitGroup
	var servers []*http.Server
	exits := make(chan error, 2)
	listen := func(addr string, h http.Handler) {
		if addr == "" {
			return
		}
		srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 2 * time.Minute, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 32 << 10}
		servers = append(servers, srv)
		workers.Go(func() {
			l, err := net.Listen("tcp", addr)
			if err == nil {
				slog.Info("listening", "address", l.Addr().String())
				err = srv.Serve(l)
			}
			if !errors.Is(err, http.ErrServerClosed) {
				exits <- err
			}
		})
	}
	workers.Go(func() {
		for ctx.Err() == nil {
			op, stop := context.WithTimeout(ctx, 30*time.Second)
			e := clickhouse.Migrate(op, c.ClickHouse)
			if e == nil {
				e = service.ReloadBlocks(op)
			}
			stop()
			if e == nil {
				close(gate.ready)
				service.Monitor(ctx)
				return
			}
			slog.Warn("schema unavailable, buffering locally", "error", e)
			select {
			case <-ctx.Done():
				return
			case <-time.After(15 * time.Second):
			}
		}
	})
	listen(c.Server.Listen, httpapi.NewWithAuth(service, c.Server))
	listen(c.Metrics.Listen, httpapi.NewMetricsWithAuth(service, c.Server))
	if c.Mode == "full" && !c.DisableJobs {
		workers.Go(func() {
			select {
			case <-ctx.Done():
				return
			case <-gate.ready:
			}
			supervise(ctx, "queue_server", service.RunJobs)
		})
	}
	if c.Mode == "full" && (c.Classifier.AutoBackfill || c.Classifier.TMDBKey != "") {
		workers.Go(func() {
			select {
			case <-ctx.Done():
				return
			case <-gate.ready:
			}
			if c.Classifier.AutoBackfill {
				for _, scope := range []string{"public", "i2p"} {
					n, e := service.Reprocess(ctx, scope, true)
					if e != nil {
						slog.Warn("classification backfill incomplete", "scope", scope, "error", e)
					} else if n > 0 {
						slog.Info("classified existing rows", "scope", scope, "count", n)
					}
				}
			}
			if c.Classifier.TMDBKey != "" {
				supervise(ctx, "tmdb", func(ctx context.Context) error {
					t, e := m.Route("http")
					if e != nil {
						return e
					}
					tr := &http.Transport{DialContext: t.DialContext, TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: 45 * time.Second}
					defer tr.CloseIdleConnections()
					engine, e := classifier.New(classifier.Options{TMDBKey: c.Classifier.TMDBKey, Language: c.Classifier.Language, Client: &http.Client{Transport: tr, Timeout: 15 * time.Second}})
					if e != nil {
						return e
					}
					service.RunEnrichment(ctx, engine)
					return ctx.Err()
				})
			}
		})
	}
	if c.Crawler.Enabled {
		workers.Go(func() {
			supervise(ctx, "dht", func(ctx context.Context) error {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-gate.ready:
				}
				dht, e := m.Route("dht")
				if e != nil {
					return e
				}
				peer, e := m.Route("metadata")
				if e != nil {
					return e
				}
				return crawler.Run(ctx, c.Crawler, dht, peer, service.Hooks(ctx, "public"))
			})
		})
	}
	if c.I2P.Enabled {
		workers.Go(func() {
			supervise(ctx, "i2p", func(ctx context.Context) error {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-gate.ready:
				}
				return i2p.Run(ctx, c.I2P, c.Crawler, service.Hooks(ctx, "i2p"), service.I2PMagnets())
			})
		})
	}
	select {
	case err = <-exits:
	case <-ctx.Done():
	}
	cancel()
	shutdown, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	for _, srv := range servers {
		if e := srv.Shutdown(shutdown); e != nil {
			_ = srv.Close()
		}
	}
	workers.Wait()
	return errors.Join(err, service.Close(shutdown))
}
