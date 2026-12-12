package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"magnetharvester/internal/config"
	"magnetharvester/internal/ingest"
	"magnetharvester/internal/model"
	"magnetharvester/internal/storage/clickhouse"
)

type processArgs struct {
	model.BatchOptions
	hashes           []string
	server, tokenEnv string
	sync             bool
}

func parseProcessing(args []string, out io.Writer) (processArgs, error) {
	var p processArgs
	cmd := args[0]
	args = args[1:]
	mode := "default"
	if cmd == "process" {
		mode = "rematch"
	}
	if cmd == "reprocess" && len(args) > 0 && (args[0] == "public" || args[0] == "i2p") {
		// Preserve the existing synchronous positional form.
		p.Scope, p.sync, args = args[0], true, args[1:]
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(out)
	fs.StringVar(&p.server, "server", "", "running service base URL (otherwise use the local WAL)")
	fs.StringVar(&p.tokenEnv, "token-env", "", "read remote administrator token from this environment variable instead of server.token")
	if p.Scope == "" {
		fs.StringVar(&p.Scope, "scope", "public", "public or i2p")
	}
	classifyMode := fs.String("classifyMode", mode, "default or rematch")
	flags := fs.String("classifierFlags", "{}", "runtime flags as a JSON object")
	fs.StringVar(&p.ClassifierWorkflow, "classifierWorkflow", "", "configured workflow name")
	fs.BoolVar(&p.APIsDisabled, "apisDisabled", false, "disable API enrichment")
	fs.BoolVar(&p.LocalSearchDisabled, "localSearchDisabled", false, "disable local metadata lookups")
	if cmd == "process" {
		fs.Func("infoHash", "one or more hex hashes (comma-separated or repeated)", func(v string) error {
			for raw := range strings.SplitSeq(v, ",") {
				h := strings.ToLower(strings.TrimSpace(raw))
				if len(h) != 40 && len(h) != 64 {
					return errors.New("expected 40 or 64 hexadecimal characters")
				}
				if _, err := hex.DecodeString(h); err != nil {
					return errors.New("invalid hexadecimal hash")
				}
				if !slices.Contains(p.hashes, h) {
					p.hashes = append(p.hashes, h)
				}
				if len(p.hashes) > 100 {
					return errors.New("at most 100 hashes per invocation")
				}
			}
			return nil
		})
	} else {
		fs.BoolVar(&p.sync, "sync", p.sync, "process locally and wait for completion")
		fs.IntVar(&p.BatchSize, "batchSize", 100, "records per batch (1..500)")
		fs.IntVar(&p.ChunkSize, "chunkSize", 10000, "records per queue turn (1..1000000)")
		fs.BoolVar(&p.Orphans, "orphans", false, "select only unclassified records")
		fs.BoolVar(&p.Purge, "purge", false, "clear non-running jobs before enqueueing")
		for _, name := range []string{"contentType", "contentTypes"} {
			fs.Func(name, "filter by content type, or null (comma-separated or repeated)", func(value string) error {
				for token := range strings.SplitSeq(value, ",") {
					kind := strings.TrimSpace(token)
					if kind == "null" {
						kind = ""
					} else if !model.ValidContentType(kind) {
						return errors.New("unknown content type")
					}
					if !slices.Contains(p.ContentTypes, kind) {
						p.ContentTypes = append(p.ContentTypes, kind)
					}
				}
				return nil
			})
		}
	}
	if err := fs.Parse(args); err != nil {
		return p, err
	}
	if fs.NArg() != 0 {
		return p, errors.New("unexpected positional argument")
	}
	if cmd == "process" && len(p.hashes) == 0 {
		return p, errors.New("process requires --infoHash")
	}
	if cmd == "reprocess" && (p.BatchSize < 1 || p.ChunkSize < 1) {
		return p, errors.New("batchSize and chunkSize must be positive")
	}
	if p.sync && (p.server != "" || p.Purge) {
		return p, errors.New("synchronous reprocessing cannot combine --server or --purge")
	}
	if p.tokenEnv != "" && p.server == "" {
		return p, errors.New("--token-env requires --server")
	}
	if *classifyMode != "default" && *classifyMode != "rematch" {
		return p, errors.New("--classifyMode requires default or rematch")
	}
	p.ClassifierRematch = *classifyMode == "rematch"
	if len(*flags) > 8192 || json.Unmarshal([]byte(*flags), &p.ClassifierFlags) != nil || p.ClassifierFlags == nil {
		return p, errors.New("--classifierFlags requires a JSON object up to 8 KiB")
	}
	if err := p.Normalize(); err != nil {
		return p, err
	}
	return p, nil
}

func processingCommand(ctx context.Context, cfg config.Config, args []string, out io.Writer) error {
	p, err := parseProcessing(args, out)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	if p.server != "" {
		token := cfg.Server.Token
		if p.tokenEnv != "" {
			token = os.Getenv(p.tokenEnv)
			if token == "" {
				return errors.New("remote token environment variable missing or empty")
			}
		}
		return remoteProcessing(ctx, p, token, out)
	}
	if cfg.Mode != "full" {
		return errors.New("processing requires full mode")
	}
	if err = clickhouse.Migrate(ctx, cfg.ClickHouse); err != nil {
		return err
	}
	db, err := clickhouse.Open(cfg.ClickHouse)
	if err != nil {
		return err
	}
	defer db.Close()
	s, err := ingest.Open(cfg, db)
	if err != nil {
		return fmt.Errorf("open local processing state (stop the service or use --server if its WAL is locked): %w", err)
	}
	err = localProcessing(ctx, s, p, out)
	closeCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return errors.Join(err, s.Close(closeCtx))
}

func localProcessing(ctx context.Context, s *ingest.Service, p processArgs, out io.Writer) error {
	var n int
	var err error
	switch {
	case len(p.hashes) > 0:
		n, err = s.ProcessHashes(ctx, p.Scope, p.hashes, p.ReprocessOptions)
	case p.sync:
		n, err = s.ReprocessWith(ctx, p.BatchOptions)
	default:
		j, e := s.Enqueue(ctx, p.BatchOptions)
		if e != nil {
			return e
		}
		_, e = fmt.Fprintf(out, "queued %s (%s)\n", j.ID, j.Queue)
		return e
	}
	_, e := fmt.Fprintf(out, "reclassified %d records\n", n)
	return errors.Join(err, e)
}

func remoteProcessing(ctx context.Context, p processArgs, token string, out io.Writer) error {
	base, err := url.Parse(p.server)
	if err != nil || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || base.Scheme != "http" && base.Scheme != "https" {
		return errors.New("--server requires an HTTP(S) base URL without credentials, query or fragment")
	}
	target := base.JoinPath("api/jobs/reprocess")
	var payload any = p.BatchOptions
	if len(p.hashes) > 0 {
		target = base.JoinPath("graphql")
		flags, err := json.Marshal(p.ClassifierFlags)
		if err != nil {
			return err
		}
		input := map[string]any{"scope": p.Scope, "infoHashes": p.hashes, "apisDisabled": p.APIsDisabled, "localSearchDisabled": p.LocalSearchDisabled,
			"classifierFlags": string(flags), "classifierWorkflow": p.ClassifierWorkflow, "classifierRematch": p.ClassifierRematch}
		payload = map[string]any{"query": `mutation Process($input:TorrentReprocessInput!){torrent{reprocess(input:$input)}}`, "variables": map[string]any{"input": input}}
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	// Credentials belong to the chosen server. Never use ambient proxies or
	// follow redirects from an administration endpoint.
	client := http.Client{Transport: &http.Transport{}, Timeout: 35 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusAccepted && res.StatusCode != http.StatusOK {
		return fmt.Errorf("server rejected request (HTTP %d)", res.StatusCode)
	}
	dec := json.NewDecoder(io.LimitReader(res.Body, 64<<10))
	if len(p.hashes) > 0 {
		var result struct {
			Data   struct{ Torrent map[string]json.RawMessage }
			Errors []json.RawMessage
		}
		if dec.Decode(&result) != nil || len(result.Errors) > 0 || string(result.Data.Torrent["reprocess"]) != "null" {
			return errors.New("remote reprocessing not confirmed, check permissions, hashes and workflow")
		}
		_, err = fmt.Fprintf(out, "reprocessed %d hashes\n", len(p.hashes))
		return err
	}
	var job model.Job
	if dec.Decode(&job) != nil || job.ID == "" || job.Queue == "" {
		return errors.New("remote enqueue not confirmed")
	}
	_, err = fmt.Fprintf(out, "queued %s (%s)\n", job.ID, job.Queue)
	return err
}
