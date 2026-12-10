package main

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"time"
)

// report logs the status of every configured list, then lists removed from the config,
// then the cycle summary. It returns false when at least one list could not be fetched.
func report(results []ListResult, stats map[string]*Stats, elapsed time.Duration) (complete bool) {
	var total Stats
	failed := 0
	configured := make(map[string]bool, len(results))

	for _, r := range results {
		name := r.List.Name
		configured[name] = true
		st := statsOf(stats, name)
		total.add(st)

		attrs := []any{"name", name, "list", r.List.target()}
		switch {
		case r.Err != nil:
			failed++
			slog.Warn("list skipped, existing entries kept", append(attrs, "kept", st.Unchanged, "err", r.Err)...)
		case st.Rejected > 0:
			attrs = append(attrs, "prefixes", len(r.Prefixes))
			attrs = append(attrs, st.counts()...)
			slog.Warn("list synced with rejected entries", append(attrs, "rejected", st.Rejected, "first_error", st.FirstReject)...)
		default:
			attrs = append(attrs, "prefixes", len(r.Prefixes))
			slog.Info("list synced", append(attrs, st.counts()...)...)
		}
	}

	for _, name := range slices.Sorted(maps.Keys(stats)) {
		if configured[name] {
			continue
		}
		total.add(stats[name])
		slog.Info("list removed from config, entries deleted", "name", name, "removed", stats[name].Removed)
	}

	level := slog.LevelInfo
	if failed > 0 || total.Rejected > 0 {
		level = slog.LevelWarn
	}
	attrs := []any{"lists", len(results), "failed", failed}
	attrs = append(attrs, total.counts()...)
	attrs = append(attrs, "rejected", total.Rejected, "duration", elapsed.Round(time.Millisecond).String())
	slog.Log(context.Background(), level, "sync finished", attrs...)
	return failed == 0
}

func statsOf(stats map[string]*Stats, name string) *Stats {
	if st := stats[name]; st != nil {
		return st
	}
	return &Stats{}
}

func (s *Stats) add(o *Stats) {
	s.Added += o.Added
	s.Updated += o.Updated
	s.Removed += o.Removed
	s.Unchanged += o.Unchanged
	s.Duplicates += o.Duplicates
	s.Rejected += o.Rejected
}

func (s *Stats) counts() []any {
	out := []any{"added", s.Added, "updated", s.Updated, "removed", s.Removed, "unchanged", s.Unchanged}
	if s.Duplicates > 0 {
		out = append(out, "duplicates", s.Duplicates)
	}
	return out
}
