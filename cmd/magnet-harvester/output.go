package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go.yaml.in/yaml/v3"
	"io"
	"magnetharvester/internal/classifier"
	"magnetharvester/internal/config"
	"maps"
	"slices"
)

func printData(data []byte, args []string, format string, w io.Writer) error {
	f := flag.NewFlagSet("output", flag.ContinueOnError)
	f.SetOutput(w)
	f.StringVar(&format, "format", format, "yaml, json or table")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	var raw any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return err
	}
	switch format {
	case "yaml", "yml":
		return yaml.NewEncoder(w).Encode(raw)
	case "json":
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(raw)
	case "table":
		var show func(string, any) error
		show = func(k string, v any) error {
			if m, ok := v.(map[string]any); ok {
				for _, name := range slices.Sorted(maps.Keys(m)) {
					if err := show(k+name+".", m[name]); err != nil {
						return err
					}
				}
				return nil
			}
			b, err := json.Marshal(v)
			if err != nil {
				return err
			}
			if k != "" {
				k = k[:len(k)-1]
			}
			_, err = fmt.Fprintf(w, "%s\t%s\n", k, b)
			return err
		}
		return show("", raw)
	default:
		return errors.New("unknown format")
	}
}
func configOutput(c config.Config, _ string, args []string, w io.Writer) error {
	data, err := c.Show()
	if err != nil {
		return err
	}
	return printData(data, args, "yaml", w)
}
func workerOutput(args []string, w io.Writer) error {
	return printData([]byte("[http_server,queue_server,dht_crawler,i2p]"), args, "yaml", w)
}
func classifierCommand(engine *classifier.Engine, args []string, w io.Writer) error {
	if args[0] == "schema" {
		return printData([]byte(classifier.WorkflowSchema), args[1:], "json", w)
	}
	data, err := engine.SourceYAML()
	if err != nil {
		return err
	}
	return printData(data, args[1:], "yaml", w)
}
