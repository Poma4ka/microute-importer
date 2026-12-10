package main

import (
	"strings"
	"testing"
	"time"
)

func TestParseConfig(t *testing.T) {
	cfg, err := parseConfig([]byte(`
interval: 6h
sources:
  - name: aws
    list: fin-dc
    url: https://example.com/aws.txt
  - name: manual
    list: fin-dc
    addresses: [203.0.113.7, 2001:db8::/32]
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Interval != 6*time.Hour || len(cfg.Sources) != 2 || len(cfg.Sources[1].static) != 2 {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if c := cfg.Sources[0].comment(); c != "microute:aws" {
		t.Fatalf("comment = %s", c)
	}
}

func TestParseConfigErrors(t *testing.T) {
	cases := map[string]string{
		"interval":  "interval: 10s\nsources: [{name: a, list: l, url: u}]",
		"no source": "interval: 1h\nsources: []",
		"dup":       "interval: 1h\nsources: [{name: a, list: l, url: u}, {name: a, list: l, url: u}]",
		"name":      "interval: 1h\nsources: [{name: 'a b', list: l, url: u}]",
		"list":      "interval: 1h\nsources: [{name: a, url: u}]",
		"empty":     "interval: 1h\nsources: [{name: a, list: l}]",
		"address":   "interval: 1h\nsources: [{name: a, list: l, addresses: [1.2.3]}]",
		"typo":      "interval: 1h\nsources: [{name: a, list: l, urll: u}]",
	}
	for name, doc := range cases {
		if _, err := parseConfig([]byte(doc)); err == nil {
			t.Errorf("%s: expected error", name)
		} else if testing.Verbose() {
			t.Logf("%s: %s", name, strings.TrimSpace(err.Error()))
		}
	}
}
