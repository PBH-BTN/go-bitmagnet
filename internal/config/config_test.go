package config

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yml")
	if e := os.WriteFile(p, []byte(body), 0600); e != nil {
		t.Fatal(e)
	}
	return p
}
func TestOverrideAndRedaction(t *testing.T) {
	t.Setenv("MH_WRITER_FLUSH_INTERVAL_MS", "125")
	t.Setenv("MH_CACHE_KNOWN_HASH_CAPACITY", "8192")
	t.Setenv("MH_NETWORK_TRANSPORTS_TAIL_AUTH_KEY", "secretvalue")
	t.Setenv("PASSWORD_TEST", "secretvalue: #x")
	c, err := Load(write(t, `writer:
  flush_interval_ms: 99999
  batch_size: 44
clickhouse:
  password: "${PASSWORD_TEST}"
network:
  routes:
    dht: direct
    metadata: tail
  transports:
    tail:
      type: tailscale
      state_dir: data
      exit_node: chosen
i2p:
  trackers: ["http://example.i2p/secretvalue"]
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Writer.FlushMS != 125 || c.Writer.BatchSize != 44 || c.Cache.Known != 8192 || c.Network.Transports["tail"].AuthKey != "secretvalue" || c.ClickHouse.Password != "secretvalue: #x" {
		t.Fatal("incorrect env precedence")
	}
	out, err := c.Show()
	if err != nil || bytes.Contains(out, []byte("secretvalue")) {
		t.Fatal("secret in output")
	}
	if c.I2P.Trackers[0] != "http://example.i2p/secretvalue" {
		t.Fatal("redaction changed live config")
	}
}
func TestRejectedSettings(t *testing.T) {
	for _, body := range []string{
		"network: {routes: {clickhouse: direct}}",
		"network: {routes: {dht: prox}, transports: {prox: {type: http, url: 'http://127.0.0.1:8088'}}}",
		"clickhouse: {proxy: socks5}",
		"writer: {batch_size: 0}", "cache: {activity_capacity: -1}",
		"server: {listen: '0.0.0.0:8080'}",
	} {
		t.Run(body, func(t *testing.T) {
			t.Setenv("MH_SERVER_TOKEN", "")
			if _, err := Load(write(t, body)); err == nil {
				t.Fatalf("accepted %s", body)
			}
		})
	}
}
func TestExample(t *testing.T) {
	if _, err := Load("../../config.example.yml"); err != nil {
		t.Fatal(err)
	}
}
