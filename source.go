package main

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

var httpClient = &http.Client{Timeout: 60 * time.Second}

// ListResult holds the prefixes of one list; Err means its entries must be left untouched.
type ListResult struct {
	List     List
	Prefixes []netip.Prefix
	Err      error
}

// fetchLists downloads all lists in parallel and returns the results in config order.
func fetchLists(ctx context.Context, lists []List) []ListResult {
	results := make([]ListResult, len(lists))
	var wg sync.WaitGroup
	for i, l := range lists {
		wg.Go(func() {
			results[i] = ListResult{List: l}
			results[i].Prefixes, results[i].Err = collect(ctx, l)
		})
	}
	wg.Wait()
	return results
}

func collect(ctx context.Context, l List) ([]netip.Prefix, error) {
	prefixes := append([]netip.Prefix(nil), l.static...)
	if l.URL != "" {
		start := time.Now()
		fetched, err := download(ctx, l.URL)
		elapsed := time.Since(start).Round(time.Millisecond).String()
		if err != nil {
			slog.Warn("list download failed", "name", l.Name, "duration", elapsed, "err", err)
			return nil, err
		}
		slog.Info("list downloaded", "name", l.Name, "prefixes", len(fetched), "duration", elapsed)
		n := len(prefixes)
		for _, p := range fetched {
			if l.allows(p) {
				prefixes = append(prefixes, p)
			}
		}
		if len(prefixes) == n {
			return nil, fmt.Errorf("downloaded list has no %s prefixes", l.family)
		}
	}
	return aggregate(prefixes), nil
}

func download(ctx context.Context, url string) ([]netip.Prefix, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}

	var out []netip.Prefix
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		if p, ok := parseLine(sc.Text()); ok {
			out = append(out, p)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	return out, nil
}

// parseLine takes the first token of a line ("1.2.3.0/24 # aws", "1.2.3.4,foo") as an IP or CIDR.
// CRLF line endings and a UTF-8 BOM are tolerated; anything else unparsable is skipped.
func parseLine(line string) (netip.Prefix, bool) {
	line = strings.TrimPrefix(line, "\ufeff")
	if i := strings.IndexAny(line, "#;"); i >= 0 {
		line = line[:i]
	}
	fields := strings.FieldsFunc(line, func(r rune) bool {
		return unicode.IsSpace(r) || r == ','
	})
	if len(fields) == 0 {
		return netip.Prefix{}, false
	}
	return parsePrefix(fields[0])
}

// parsePrefix accepts an IP or CIDR and returns a masked prefix with IPv4-mapped IPv6 unwrapped.
func parsePrefix(s string) (netip.Prefix, bool) {
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Prefix{}, false
		}
		if p.Addr().Is4In6() {
			if p.Bits() < 96 {
				return netip.Prefix{}, false
			}
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		return p.Masked(), true
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, false
	}
	a = a.Unmap().WithZone("")
	return netip.PrefixFrom(a, a.BitLen()), true
}

// aggregate removes duplicates and nested prefixes and merges adjacent siblings into their parent.
func aggregate(ps []netip.Prefix) []netip.Prefix {
	sort.Slice(ps, func(i, j int) bool {
		if c := ps[i].Addr().Compare(ps[j].Addr()); c != 0 {
			return c < 0
		}
		return ps[i].Bits() < ps[j].Bits()
	})

	out := make([]netip.Prefix, 0, len(ps))
	for _, p := range ps {
		if n := len(out); n > 0 && out[n-1].Overlaps(p) {
			continue // sorted by address then length, so p lies inside out[n-1]
		}
		out = append(out, p)
		for len(out) >= 2 {
			a, b := out[len(out)-2], out[len(out)-1]
			if a.Bits() != b.Bits() || a.Bits() == 0 || a.Addr().BitLen() != b.Addr().BitLen() {
				break
			}
			parent := netip.PrefixFrom(a.Addr(), a.Bits()-1).Masked()
			if parent.Addr() != a.Addr() || !parent.Contains(b.Addr()) {
				break
			}
			out = append(out[:len(out)-2], parent)
		}
	}
	return out
}
