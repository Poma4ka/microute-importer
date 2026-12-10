package main

import (
	"errors"
	"fmt"
	"net/netip"
	"testing"
)

func prefixes(t *testing.T, ss ...string) []netip.Prefix {
	t.Helper()
	out := make([]netip.Prefix, 0, len(ss))
	for _, s := range ss {
		p, ok := parsePrefix(s)
		if !ok {
			t.Fatalf("bad prefix %q", s)
		}
		out = append(out, p)
	}
	return out
}

func owned(t *testing.T, list, source, addr string) entry {
	return entry{List: list, Prefix: prefixes(t, addr)[0], Comment: commentPrefix + source}
}

func TestBuildPlan(t *testing.T) {
	current := map[entry]string{
		owned(t, "fin-dc", "aws", "3.0.0.0/24"):  "*1", // still present
		owned(t, "fin-dc", "aws", "3.0.9.0/24"):  "*2", // gone from source
		owned(t, "fin-dc", "gcp", "34.0.0.0/16"): "*3", // gcp fetch failed: kept
		owned(t, "fin-dc", "old", "9.9.9.9"):     "*4", // source removed from config
	}
	results := []SourceResult{
		{Source: Source{Name: "aws", List: "fin-dc"}, Prefixes: prefixes(t, "3.0.0.0/24", "3.0.1.0/24", "2600::/40")},
		{Source: Source{Name: "gcp", List: "fin-dc"}, Err: errors.New("timeout")},
		{Source: Source{Name: "dup", List: "fin-dc"}, Prefixes: prefixes(t, "3.0.1.0/24", "5.5.5.0/24")},
	}

	p := buildPlan(current, results, false)

	if got := fmt.Sprint(p.Remove); got != "[*2 *4]" {
		t.Errorf("remove = %s", got)
	}
	want := fmt.Sprint([]entry{
		owned(t, "fin-dc", "aws", "3.0.1.0/24"),
		owned(t, "fin-dc", "dup", "5.5.5.0/24"),
	})
	if got := fmt.Sprint(p.Add); got != want {
		t.Errorf("add = %s, want %s", got, want)
	}

	current6 := map[entry]string{owned(t, "fin-dc", "aws", "2600::/40"): "*5"}
	if p6 := buildPlan(current6, results, true); len(p6.Remove) != 0 || len(p6.Add) != 0 {
		t.Errorf("ipv6 plan = %+v, want empty", p6)
	}
}

func TestFormatAddress(t *testing.T) {
	for in, want := range map[string]string{
		"1.2.3.4":     "1.2.3.4",
		"1.2.3.0/24":  "1.2.3.0/24",
		"2001:db8::1": "2001:db8::1/128",
	} {
		if got := formatAddress(prefixes(t, in)[0]); got != want {
			t.Errorf("formatAddress(%s) = %s, want %s", in, got, want)
		}
	}
}
