package main

import (
	"testing"

	"magnetharvester/internal/config"
)

func TestSelectWorkers(t *testing.T) {
	c := config.Defaults()
	if e := selectWorkers(&c, []string{"--keys=http_server", "--keys=queue_server"}); e != nil || c.Crawler.Enabled || c.I2P.Enabled || c.Server.Listen == "" || !c.Classifier.AutoBackfill {
		t.Fatal(e)
	}
	c = config.Defaults()
	if e := selectWorkers(&c, []string{"--keys=dht_crawler"}); e != nil || !c.Crawler.Enabled || c.Server.Listen != "" || c.Classifier.AutoBackfill {
		t.Fatal(e)
	}
	for _, args := range [][]string{{}, {"--keys=invalid"}, {"--keys=i2p"}, {"--keys=dht_crawler", "--all"}} {
		c = config.Defaults()
		if e := selectWorkers(&c, args); e == nil {
			t.Fatal(args)
		}
	}
}
