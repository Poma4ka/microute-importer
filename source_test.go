package main

import (
	"fmt"
	"testing"
)

func TestParseLine(t *testing.T) {
	cases := map[string]string{
		"1.2.3.4":               "1.2.3.4/32",
		"  1.2.3.0/24 # aws  ":  "1.2.3.0/24",
		"1.2.3.77/24,eu-west-1": "1.2.3.0/24",
		"2001:db8::1":           "2001:db8::1/128",
		"::ffff:8.8.8.0/120":    "8.8.8.0/24",
	}
	for in, want := range cases {
		p, ok := parseLine(in)
		if !ok || p.String() != want {
			t.Errorf("parseLine(%q) = %v, %v; want %s", in, p, ok, want)
		}
	}
	for _, in := range []string{"", "# comment", "deadbeef", "example.com", "1.2.3.4/33"} {
		if p, ok := parseLine(in); ok {
			t.Errorf("parseLine(%q) = %v; want rejected", in, p)
		}
	}
}

func TestAggregate(t *testing.T) {
	got := fmt.Sprint(aggregate(prefixes(t,
		"10.0.1.0/24", "10.0.0.0/24", "10.0.0.5", "10.0.0.0/24", "10.0.2.0/23",
		"1.1.1.1", "2001:db8::/33", "2001:db8:8000::/33", "10.0.4.0/24",
	)))
	want := "[1.1.1.1/32 10.0.0.0/22 10.0.4.0/24 2001:db8::/32]"
	if got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
