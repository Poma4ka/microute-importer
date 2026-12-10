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
family: ipv4
lists:
  - name: aws
    url: https://example.com/aws.txt
    list: fin-dc
    comment: AWS ranges
    timeout: 2d
    disabled: no
  - name: manual
    addresses: [203.0.113.7]
    list: fin-dc
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Interval != 6*time.Hour || cfg.Family != familyIPv4 || len(cfg.Lists) != 2 {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	aws, manual := cfg.Lists[0], cfg.Lists[1]
	if aws.family != familyIPv4 || len(manual.static) != 1 {
		t.Errorf("family = %s, static = %v", aws.family, manual.static)
	}
	if aws.target() != "fin-dc" || aws.comment() != "microute:aws AWS ranges" {
		t.Errorf("list/comment = %s, %s", aws.target(), aws.comment())
	}
	// YAML booleans and durations are kept as text and passed to RouterOS verbatim.
	if got := fmt.Sprint(propArgs(aws)); got != "[=disabled=no =timeout=2d]" {
		t.Errorf("propArgs = %s", got)
	}

	def, err := parseConfig([]byte("interval: 1h\nlists: [{name: a, url: u, list: l}]"))
	if err != nil || def.Family != familyAll || def.Lists[0].family != familyAll {
		t.Errorf("default family: %+v, %v", def, err)
	}
}

func TestParseConfigErrors(t *testing.T) {
	cases := map[string]string{
		"interval":  "interval: 10s\nlists: [{name: a, url: u, list: l}]",
		"no lists":  "interval: 1h\nlists: []",
		"old key":   "interval: 1h\nsources: [{name: a, url: u, list: l}]",
		"dup":       "interval: 1h\nlists: [{name: a, url: u, list: l}, {name: a, url: u, list: l}]",
		"name":      "interval: 1h\nlists: [{name: 'a b', url: u, list: l}]",
		"no list":   "interval: 1h\nlists: [{name: a, url: u, comment: c}]",
		"empty":     "interval: 1h\nlists: [{name: a, list: l}]",
		"address":   "interval: 1h\nlists: [{name: a, addresses: [1.2.3], list: l}]",
		"family":    "interval: 1h\nfamily: ip4\nlists: [{name: a, url: u, list: l}]",
		"mismatch":  "interval: 1h\nfamily: ipv4\nlists: [{name: a, addresses: ['2001:db8::/32'], list: l}]",
		"list fam":  "interval: 1h\nlists: [{name: a, url: u, list: l, family: ipv4}]",
		"reserved":  "interval: 1h\nlists: [{name: a, url: u, list: l, address: 1.1.1.1}]",
		"bad key":   "interval: 1h\nlists: [{name: a, url: u, list: l, 'x=y': z}]",
		"structure": "interval: 1h\nlists: [{name: a, url: u, list: l, options: {timeout: 1d}}]",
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
