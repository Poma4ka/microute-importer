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

func lp(t *testing.T, list, addr string) listPrefix {
	return listPrefix{List: list, Prefix: prefixes(t, addr)[0]}
}

func src(name string, opts ...string) Source {
	s := Source{Name: name, Options: map[string]string{"list": "fin-dc"}}
	for i := 0; i+1 < len(opts); i += 2 {
		s.Options[opts[i]] = opts[i+1]
	}
	return s
}

func TestBuildPlan(t *testing.T) {
	aws := src("aws", "comment", "AWS ranges", "disabled", "no")
	current := map[listPrefix]routerEntry{
		lp(t, "fin-dc", "3.0.0.0/24"):  {ID: "*1", Comment: "microute:aws AWS ranges", Props: map[string]string{"disabled": "false"}},
		lp(t, "fin-dc", "3.0.9.0/24"):  {ID: "*2", Comment: "microute:aws AWS ranges"},                                               // gone from source
		lp(t, "fin-dc", "34.0.0.0/16"): {ID: "*3", Comment: "microute:gcp"},                                                          // gcp failed: kept
		lp(t, "fin-dc", "9.9.9.9/32"):  {ID: "*4", Comment: "microute:old"},                                                          // source removed from config
		lp(t, "fin-dc", "3.0.2.0/24"):  {ID: "*5", Comment: "microute:aws old text", Props: map[string]string{"disabled": "false"}},  // comment changed
		lp(t, "fin-dc", "3.0.3.0/24"):  {ID: "*6", Comment: "microute:aws AWS ranges", Props: map[string]string{"disabled": "true"}}, // option changed
		lp(t, "fin-dc", "5.5.5.0/24"):  {ID: "*7", Comment: "microute:old"},                                                          // moves to source dup
	}
	results := []SourceResult{
		{Source: aws, Prefixes: prefixes(t, "3.0.0.0/24", "3.0.1.0/24", "3.0.2.0/24", "3.0.3.0/24", "2600::/40")},
		{Source: src("gcp"), Err: errors.New("timeout")},
		{Source: src("dup"), Prefixes: prefixes(t, "3.0.1.0/24", "5.5.5.0/24", "34.0.0.0/16")},
	}

	p := buildPlan(current, results, false)

	if got := fmt.Sprint(p.Remove); got != "[*2 *4]" {
		t.Errorf("remove = %s", got)
	}
	var adds []string
	for _, a := range p.Add {
		adds = append(adds, a.Source.Name+":"+a.Prefix.String())
	}
	if got := fmt.Sprint(adds); got != "[aws:3.0.1.0/24]" {
		t.Errorf("add = %s", got)
	}
	var upds []string
	for _, u := range p.Update {
		upds = append(upds, fmt.Sprint(u.Source.Name, u.IDs))
	}
	if got := fmt.Sprint(upds); got != "[aws[*5 *6] dup[*7]]" {
		t.Errorf("update = %s", got)
	}
	if p.Unchanged != 2 { // *1 and the kept *3
		t.Errorf("unchanged = %d", p.Unchanged)
	}

	current6 := map[listPrefix]routerEntry{
		lp(t, "fin-dc", "2600::/40"): {ID: "*8", Comment: "microute:aws AWS ranges", Props: map[string]string{"disabled": "false"}},
	}
	if p6 := buildPlan(current6, results, true); len(p6.Remove)+len(p6.Add)+len(p6.Update) != 0 {
		t.Errorf("ipv6 plan = %+v, want no changes", p6)
	}
}

func TestBuildPlanTimeoutRefresh(t *testing.T) {
	s := src("tmp", "timeout", "1d")
	current := map[listPrefix]routerEntry{
		lp(t, "fin-dc", "1.1.1.1/32"): {ID: "*1", Comment: "microute:tmp", Props: map[string]string{"timeout": "23h59m"}},
	}
	p := buildPlan(current, []SourceResult{{Source: s, Prefixes: prefixes(t, "1.1.1.1")}}, false)
	if len(p.Update) != 1 || fmt.Sprint(p.Update[0].IDs) != "[*1]" {
		t.Fatalf("update = %+v, want timeout refresh of *1", p.Update)
	}
}

func TestBuildPlanDynamicToStatic(t *testing.T) {
	current := map[listPrefix]routerEntry{
		lp(t, "fin-dc", "1.1.1.1/32"): {ID: "*1", Comment: "microute:a", Dynamic: true},
		lp(t, "fin-dc", "2.2.2.2/32"): {ID: "*2", Comment: "microute:b", Dynamic: true, Props: map[string]string{"dynamic": "true"}},
	}
	results := []SourceResult{
		{Source: src("a"), Prefixes: prefixes(t, "1.1.1.1")},
		{Source: src("b", "dynamic", "yes"), Prefixes: prefixes(t, "2.2.2.2")},
	}
	p := buildPlan(current, results, false)
	if fmt.Sprint(p.Remove) != "[*1]" || len(p.Add) != 1 || p.Add[0].Source.Name != "a" || p.Unchanged != 1 {
		t.Fatalf("plan = %+v, want *1 recreated and *2 unchanged", p)
	}
}

func TestSourceOptions(t *testing.T) {
	s := src("aws", "comment", "AWS", "timeout", "1d", "disabled", "yes")
	if s.comment() != "microute:aws AWS" || src("x").comment() != "microute:x" {
		t.Errorf("comment = %q", s.comment())
	}
	if got := fmt.Sprint(propArgs(s)); got != "[=disabled=yes =timeout=1d]" {
		t.Errorf("propArgs = %s", got)
	}
	if ownerOf("microute:aws AWS ranges") != "aws" || ownerOf("microute:x") != "x" {
		t.Error("ownerOf")
	}
	keys := optionKeys([]SourceResult{{Source: s}, {Source: src("b", "timeout", "1h")}})
	if fmt.Sprint(keys) != "[disabled timeout]" {
		t.Errorf("optionKeys = %v", keys)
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
