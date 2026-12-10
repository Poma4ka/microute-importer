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

func mkList(name string, props ...string) List {
	l := List{Name: name, Props: map[string]string{"list": "fin-dc"}}
	for i := 0; i+1 < len(props); i += 2 {
		l.Props[props[i]] = props[i+1]
	}
	return l
}

func removeIDs(p plan) string {
	var out []string
	for _, r := range p.Remove {
		out = append(out, r.Owner+":"+r.ID)
	}
	return fmt.Sprint(out)
}

func TestBuildPlan(t *testing.T) {
	aws := mkList("aws", "comment", "AWS ranges", "disabled", "no")
	current := map[listPrefix]routerEntry{
		lp(t, "fin-dc", "3.0.0.0/24"):  {ID: "*1", Comment: "microute:aws AWS ranges", Props: map[string]string{"disabled": "false"}},
		lp(t, "fin-dc", "3.0.9.0/24"):  {ID: "*2", Comment: "microute:aws AWS ranges"},                                               // gone from source
		lp(t, "fin-dc", "34.0.0.0/16"): {ID: "*3", Comment: "microute:gcp"},                                                          // gcp failed: kept
		lp(t, "fin-dc", "9.9.9.9/32"):  {ID: "*4", Comment: "microute:old"},                                                          // removed from config
		lp(t, "fin-dc", "3.0.2.0/24"):  {ID: "*5", Comment: "microute:aws old text", Props: map[string]string{"disabled": "false"}},  // comment changed
		lp(t, "fin-dc", "3.0.3.0/24"):  {ID: "*6", Comment: "microute:aws AWS ranges", Props: map[string]string{"disabled": "true"}}, // property changed
		lp(t, "fin-dc", "5.5.5.0/24"):  {ID: "*7", Comment: "microute:old"},                                                          // moves to dup
	}
	results := []ListResult{
		{List: aws, Prefixes: prefixes(t, "3.0.0.0/24", "3.0.1.0/24", "3.0.2.0/24", "3.0.3.0/24", "2600::/40")},
		{List: mkList("gcp"), Err: errors.New("timeout")},
		{List: mkList("dup"), Prefixes: prefixes(t, "3.0.1.0/24", "5.5.5.0/24", "34.0.0.0/16")},
	}

	p := buildPlan(current, results, false)

	if got := removeIDs(p); got != "[aws:*2 old:*4]" {
		t.Errorf("remove = %s", got)
	}
	var adds []string
	for _, a := range p.Add {
		adds = append(adds, a.List.Name+":"+a.Prefix.String())
	}
	if got := fmt.Sprint(adds); got != "[aws:3.0.1.0/24]" {
		t.Errorf("add = %s", got)
	}
	var upds []string
	for _, u := range p.Update {
		upds = append(upds, fmt.Sprint(u.List.Name, u.IDs))
	}
	if got := fmt.Sprint(upds); got != "[aws[*5 *6] dup[*7]]" {
		t.Errorf("update = %s", got)
	}
	if got := fmt.Sprint(p.Unchanged); got != "map[aws:1 gcp:1]" {
		t.Errorf("unchanged = %s", got)
	}
	if got := fmt.Sprint(p.Duplicates); got != "map[dup:1]" {
		t.Errorf("duplicates = %s", got)
	}

	current6 := map[listPrefix]routerEntry{
		lp(t, "fin-dc", "2600::/40"): {ID: "*8", Comment: "microute:aws AWS ranges", Props: map[string]string{"disabled": "false"}},
	}
	if p6 := buildPlan(current6, results, true); len(p6.Remove)+len(p6.Add)+len(p6.Update) != 0 {
		t.Errorf("ipv6 plan = %+v, want no changes", p6)
	}
}

func TestBuildPlanTimeoutRefresh(t *testing.T) {
	current := map[listPrefix]routerEntry{
		lp(t, "fin-dc", "1.1.1.1/32"): {ID: "*1", Comment: "microute:tmp", Props: map[string]string{"timeout": "23h59m"}},
	}
	p := buildPlan(current, []ListResult{{List: mkList("tmp", "timeout", "1d"), Prefixes: prefixes(t, "1.1.1.1")}}, false)
	if len(p.Update) != 1 || fmt.Sprint(p.Update[0].IDs) != "[*1]" {
		t.Fatalf("update = %+v, want timeout refresh of *1", p.Update)
	}
}

func TestBuildPlanDynamicToStatic(t *testing.T) {
	current := map[listPrefix]routerEntry{
		lp(t, "fin-dc", "1.1.1.1/32"): {ID: "*1", Comment: "microute:a", Dynamic: true},
		lp(t, "fin-dc", "2.2.2.2/32"): {ID: "*2", Comment: "microute:b", Dynamic: true, Props: map[string]string{"dynamic": "true"}},
	}
	results := []ListResult{
		{List: mkList("a"), Prefixes: prefixes(t, "1.1.1.1")},
		{List: mkList("b", "dynamic", "yes"), Prefixes: prefixes(t, "2.2.2.2")},
	}
	p := buildPlan(current, results, false)
	if removeIDs(p) != "[a:*1]" || len(p.Add) != 1 || p.Add[0].List.Name != "a" || p.Unchanged["b"] != 1 {
		t.Fatalf("plan = %+v, want *1 recreated and *2 unchanged", p)
	}
}

func TestListProps(t *testing.T) {
	l := mkList("aws", "comment", "AWS", "timeout", "1d", "disabled", "yes")
	if l.comment() != "microute:aws AWS" || mkList("x").comment() != "microute:x" {
		t.Errorf("comment = %q", l.comment())
	}
	if got := fmt.Sprint(propArgs(l)); got != "[=disabled=yes =timeout=1d]" {
		t.Errorf("propArgs = %s", got)
	}
	if ownerOf("microute:aws AWS ranges") != "aws" || ownerOf("microute:x") != "x" {
		t.Error("ownerOf")
	}
	keys := propKeys([]ListResult{{List: l}, {List: mkList("b", "timeout", "1h")}})
	if fmt.Sprint(keys) != "[disabled timeout]" {
		t.Errorf("propKeys = %v", keys)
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
