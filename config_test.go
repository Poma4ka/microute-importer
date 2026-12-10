package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestParseConfig(t *testing.T) {
	cfg, err := parseConfig([]byte(`
interval: 6h
sources:
  - name: aws
    url: https://example.com/aws.txt
    family: ipv4
    options:
      list: fin-dc
      comment: AWS ranges
      timeout: 2d
      disabled: no
  - name: manual
    addresses: [203.0.113.7, 2001:db8::/32]
    options:
      list: fin-dc
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Interval != 6*time.Hour || len(cfg.Sources) != 2 || len(cfg.Sources[1].static) != 2 {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	aws, manual := cfg.Sources[0], cfg.Sources[1]
	if aws.Family != familyIPv4 || manual.Family != familyAll {
		t.Errorf("families = %s, %s", aws.Family, manual.Family)
	}
	if aws.list() != "fin-dc" || aws.comment() != "microute:aws AWS ranges" {
		t.Errorf("list/comment = %s, %s", aws.list(), aws.comment())
	}
	// YAML booleans and durations are kept as text and passed to RouterOS verbatim.
	if got := fmt.Sprint(propArgs(aws)); got != "[=disabled=no =timeout=2d]" {
		t.Errorf("propArgs = %s", got)
	}
}

func TestParseConfigErrors(t *testing.T) {
	const ok = "options: {list: l}"
	cases := map[string]string{
		"interval":  "interval: 10s\nsources: [{name: a, url: u, " + ok + "}]",
		"no source": "interval: 1h\nsources: []",
		"dup":       "interval: 1h\nsources: [{name: a, url: u, " + ok + "}, {name: a, url: u, " + ok + "}]",
		"name":      "interval: 1h\nsources: [{name: 'a b', url: u, " + ok + "}]",
		"no list":   "interval: 1h\nsources: [{name: a, url: u, options: {comment: c}}]",
		"empty":     "interval: 1h\nsources: [{name: a, " + ok + "}]",
		"address":   "interval: 1h\nsources: [{name: a, addresses: [1.2.3], " + ok + "}]",
		"typo":      "interval: 1h\nsources: [{name: a, urll: u, " + ok + "}]",
		"old list":  "interval: 1h\nsources: [{name: a, url: u, list: l}]",
		"family":    "interval: 1h\nsources: [{name: a, url: u, family: ip4, " + ok + "}]",
		"mismatch":  "interval: 1h\nsources: [{name: a, family: ipv4, addresses: ['2001:db8::/32'], " + ok + "}]",
		"reserved":  "interval: 1h\nsources: [{name: a, url: u, options: {list: l, address: 1.1.1.1}}]",
		"bad key":   "interval: 1h\nsources: [{name: a, url: u, options: {list: l, 'x=y': z}}]",
	}
	for name, doc := range cases {
		if _, err := parseConfig([]byte(doc)); err == nil {
			t.Errorf("%s: expected error", name)
		} else if testing.Verbose() {
			t.Logf("%s: %s", name, strings.TrimSpace(err.Error()))
		}
	}
}

func TestExampleConfig(t *testing.T) {
	if _, err := LoadConfig("config.example.yaml"); err != nil {
		t.Fatal(err)
	}
}
