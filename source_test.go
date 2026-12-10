package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestParseLine(t *testing.T) {
	cases := map[string]string{
		"1.2.3.4":               "1.2.3.4/32",
		"  1.2.3.0/24 # aws  ":  "1.2.3.0/24",
		"1.2.3.77/24,eu-west-1": "1.2.3.0/24",
		"2001:db8::1":           "2001:db8::1/128",
		"::ffff:8.8.8.0/120":    "8.8.8.0/24",
		"1.2.3.0/24\r":          "1.2.3.0/24",
		"\ufeff1.2.3.4":         "1.2.3.4/32",
		"1.2.3.4;comment":       "1.2.3.4/32",
		"1.2.3.4\t# tab":        "1.2.3.4/32",
		"fe80::1%eth0":          "fe80::1/128",
		"2001:DB8::/32":         "2001:db8::/32",
	}
	for in, want := range cases {
		p, ok := parseLine(in)
		if !ok || p.String() != want {
			t.Errorf("parseLine(%q) = %v, %v; want %s", in, p, ok, want)
		}
	}
	for _, in := range []string{
		"", "   ", "\r", "# comment", "; comment", "// comment", "deadbeef", "example.com",
		"1.2.3.4/33", "300.1.1.1", "010.1.1.1", "1.2.3", "1.2.3.4-1.2.3.9", "1.2.3.4:80",
		"[2001:db8::1]", "<html>", "ip_prefix,region", "\x00\x01garbage",
	} {
		if p, ok := parseLine(in); ok {
			t.Errorf("parseLine(%q) = %v; want rejected", in, p)
		}
	}
}

func TestCollect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v4only.txt" {
			fmt.Fprint(w, "1.2.3.0/24\n")
			return
		}
		fmt.Fprint(w, "\ufeff# list\r\n\r\n3.0.0.0/24\r\n3.0.1.0/24 eu\r\nbroken line\r\n2600::/40\r\n<html>\r\n")
	}))
	defer srv.Close()

	cases := []struct {
		list List
		want string
	}{
		{List{URL: srv.URL + "/mixed.txt", family: familyAll}, "[3.0.0.0/23 2600::/40]"},
		{List{URL: srv.URL + "/mixed.txt", family: familyIPv4}, "[3.0.0.0/23]"},
		{List{URL: srv.URL + "/mixed.txt", family: familyIPv6, static: prefixes(t, "2001:db8::/32")}, "[2001:db8::/32 2600::/40]"},
		{List{URL: srv.URL + "/v4only.txt", family: familyIPv6}, "error"},
		{List{URL: srv.URL + "/v4only.txt", family: familyIPv6, static: prefixes(t, "2001:db8::/32")}, "error"},
	}
	for i, c := range cases {
		got, err := collect(context.Background(), c.list)
		res := fmt.Sprint(got)
		if err != nil {
			res = "error"
		}
		if res != c.want {
			t.Errorf("case %d: got %s (err %v), want %s", i, res, err, c.want)
		}
	}
}

func TestFetchListsHangingSource(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hang" {
			<-r.Context().Done()
			return
		}
		fmt.Fprint(w, "1.2.3.0/24\n")
	}))
	defer srv.Close()

	const timeout = 300 * time.Millisecond
	saved := httpClient
	httpClient = &http.Client{Timeout: timeout}
	defer func() { httpClient = saved }()

	var lists []List
	for i, path := range []string{"/hang", "/ok", "/hang", "/hang"} {
		lists = append(lists, List{Name: fmt.Sprint(i), URL: srv.URL + path, family: familyAll})
	}
	start := time.Now()
	results := fetchLists(context.Background(), lists)
	if elapsed := time.Since(start); elapsed > 2*timeout {
		t.Errorf("took %s, hanging lists must be fetched in parallel", elapsed)
	}
	for i, r := range results {
		if r.List.Name != fmt.Sprint(i) {
			t.Errorf("result %d is list %s, want config order", i, r.List.Name)
		}
		if failed := r.Err != nil; failed != (lists[i].URL != srv.URL+"/ok") {
			t.Errorf("list %d: err = %v", i, r.Err)
		}
	}
	if fmt.Sprint(results[1].Prefixes) != "[1.2.3.0/24]" {
		t.Errorf("ok list prefixes = %v", results[1].Prefixes)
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
