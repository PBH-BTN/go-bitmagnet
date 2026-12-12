package config

import (
	"bytes"
	"testing"
)

func TestModeAndLogin(t *testing.T) {
	t.Setenv("MH_MODE", "basic")
	t.Setenv("MH_SERVER_PASSWORD", "newsecret")
	t.Setenv("MH_SERVER_READER_TOKEN", "readersecret")
	t.Setenv("MH_CLASSIFIER_TMDB_KEY", "hiddenkey")
	c, e := Load(write(t, "mode: full\nserver: {listen: '0.0.0.0:18080'}"))
	if e != nil || !c.ClickHouse.Basic || c.Crawler.SaveFilesThreshold != 0 || !c.Server.Enabled() {
		t.Fatal(e)
	}
	out, e := c.Show()
	for _, v := range []string{"newsecret", "readersecret", "hiddenkey"} {
		if e != nil || bytes.Contains(out, []byte(v)) {
			t.Fatal("secret in output", e)
		}
	}
	t.Setenv("MH_MODE", "unknown")
	if _, e = Load(""); e == nil {
		t.Fatal("invalid mode")
	}
	t.Setenv("MH_MODE", "full")
	t.Setenv("MH_CLASSIFIER_TMDB_KEY", "")
	t.Setenv("MH_SERVER_TOKEN", "readersecret")
	if _, e = Load(""); e == nil {
		t.Fatal("duplicate credentials")
	}
}
