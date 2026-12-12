package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"reflect"
	"strings"

	"go.yaml.in/yaml/v3"
	"magnetharvester/internal/crawler"
	"magnetharvester/internal/i2p"
	"magnetharvester/internal/network"
	"magnetharvester/internal/storage/clickhouse"
	"magnetharvester/internal/writer"
)

type Server struct {
	Listen string `yaml:"listen"`
	Token  string `yaml:"token,omitempty"`
}
type Cache struct {
	Known      int  `yaml:"known_hash_capacity"`
	Pending    int  `yaml:"pending_hash_capacity"`
	Failed     int  `yaml:"failed_hash_capacity"`
	FailedTTL  int  `yaml:"failed_hash_ttl_seconds"`
	Activity   int  `yaml:"activity_capacity"`
	Persistent bool `yaml:"persistent"`
}
type Config struct {
	Server  Server `yaml:"server"`
	Metrics struct {
		Listen string `yaml:"listen"`
	} `yaml:"metrics"`
	ClickHouse clickhouse.Config `yaml:"clickhouse"`
	Crawler    crawler.Config    `yaml:"crawler"`
	Cache      Cache             `yaml:"cache"`
	Writer     writer.Config     `yaml:"writer"`
	Network    network.Config    `yaml:"network"`
	I2P        i2p.Config        `yaml:"i2p"`
}

func Defaults() Config {
	return Config{
		Server:     Server{Listen: "127.0.0.1:8080"},
		ClickHouse: clickhouse.DefaultConfig(), Crawler: crawler.DefaultConfig(),
		Cache:  Cache{1000000, 50000, 100000, 3600, 200000, true},
		Writer: writer.DefaultConfig(), I2P: i2p.DefaultConfig(),
		Network: network.Config{Routes: map[string]string{"dht": "direct", "metadata": "direct"}, Transports: map[string]network.TransportConfig{}},
	}
}

func Load(path string) (Config, error) {
	c := Defaults()
	if path != "" {
		data, e := os.ReadFile(path)
		if e != nil {
			return c, e
		}
		dec := yaml.NewDecoder(bytes.NewReader(data))
		dec.KnownFields(true)
		if e = dec.Decode(&c); e != nil && e != io.EOF {
			return c, e
		}
		if e = dec.Decode(&struct{}{}); e != io.EOF {
			return c, errors.New("expected one YAML document")
		}
	}
	if e := applyEnv(reflect.ValueOf(&c).Elem(), "MH"); e != nil {
		return c, e
	}
	return c, c.Validate()
}

// Environment substitution happens after YAML decoding so a credential can
// contain YAML punctuation without changing the structure of the document.
func applyEnv(v reflect.Value, prefix string) error {
	switch v.Kind() {
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			f := v.Type().Field(i)
			tag, opt, _ := strings.Cut(f.Tag.Get("yaml"), ",")
			if !f.IsExported() || tag == "-" {
				continue
			}
			p := prefix
			if opt != "inline" {
				if tag == "" {
					tag = f.Name
				}
				p += "_" + strings.ToUpper(tag)
			}
			if err := applyEnv(v.Field(i), p); err != nil {
				return err
			}
		}
	case reflect.Map:
		for _, k := range v.MapKeys() {
			t := reflect.New(v.Type().Elem()).Elem()
			t.Set(v.MapIndex(k))
			if err := applyEnv(t, prefix+"_"+strings.ToUpper(k.String())); err != nil {
				return err
			}
			v.SetMapIndex(k, t)
		}
	default:
		s, ok := os.LookupEnv(prefix)
		if v.Kind() == reflect.String {
			if ok {
				v.SetString(s)
			} else if strings.Contains(v.String(), "${") {
				v.SetString(os.ExpandEnv(v.String()))
			}
		} else if ok {
			if s == "" || yaml.Unmarshal([]byte(s), v.Addr().Interface()) != nil {
				return fmt.Errorf("invalid value for %s", prefix)
			}
		}
	}
	return nil
}
func (c Config) Validate() error {
	for _, addr := range []string{c.Server.Listen, c.Metrics.Listen} {
		if addr == "" {
			continue
		}
		host, port, e := net.SplitHostPort(addr)
		if e != nil || port == "" {
			return fmt.Errorf("invalid listen address %q", addr)
		}
		ip, _ := netip.ParseAddr(host)
		if !ip.IsLoopback() && host != "localhost" && strings.TrimSpace(c.Server.Token) == "" {
			return errors.New("server.token required when listening outside loopback")
		}
	}
	if c.Server.Listen == "" {
		return errors.New("server.listen is required")
	}
	if c.Cache.Known <= 0 || c.Cache.Pending <= 0 || c.Cache.Failed <= 0 || c.Cache.Activity <= 0 || c.Cache.FailedTTL <= 0 || c.Cache.FailedTTL > 31536000 {
		return errors.New("invalid cache capacities or TTL")
	}
	if c.Crawler.Enabled && (c.Network.Routes["dht"] == "" || c.Network.Routes["metadata"] == "") {
		return errors.New("crawler requires dht and metadata routes")
	}
	return errors.Join(c.ClickHouse.Validate(), c.Writer.Validate(), c.Crawler.Validate(), network.Validate(c.Network), c.I2P.Validate())
}
func (c Config) Show() ([]byte, error) {
	redact := func(s string) string {
		if s != "" {
			return "[redacted]"
		}
		return ""
	}
	c.ClickHouse.Password = redact(c.ClickHouse.Password)
	c.Server.Token = redact(c.Server.Token)
	c.I2P.Trackers = append([]string(nil), c.I2P.Trackers...)
	for i, tracker := range c.I2P.Trackers {
		c.I2P.Trackers[i] = redact(tracker)
	}
	transports := make(map[string]network.TransportConfig)
	for k, t := range c.Network.Transports {
		t.Password = redact(t.Password)
		t.AuthKey = redact(t.AuthKey)
		if strings.ContainsAny(t.URL, "@?") {
			t.URL = redact(t.URL)
		}
		if strings.ContainsAny(t.ControlURL, "@?") {
			t.ControlURL = redact(t.ControlURL)
		}
		transports[k] = t
	}
	c.Network.Transports = transports
	return yaml.Marshal(c)
}
