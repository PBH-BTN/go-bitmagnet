package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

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
  config check | config show  Validate or print redacted settings
  migrate | repair-aliases    Manage ClickHouse schema or rebuild v1 lookup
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
	if *file == "" {
		if _, err := os.Stat("config.yml"); !os.IsNotExist(err) {
			*file = "config.yml"
		}
	}
	cfg, err := config.Load(*file)
	if err != nil {
		return err
	}
	a := fs.Args()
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
	listen(c.Server.Listen, httpapi.New(service, c.Server.Token))
	listen(c.Metrics.Listen, httpapi.NewMetrics(service, c.Server.Token))
	if c.Crawler.Enabled {
		workers.Go(func() {
			supervise(ctx, "dht", func(ctx context.Context) error {
				m, e := network.New(ctx, c.Network)
				if e != nil {
					return e
				}
				defer m.Close()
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
