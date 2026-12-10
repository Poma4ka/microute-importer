package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/go-routeros/routeros/v3"
)

// commentPrefix marks entries owned by the service; entries without it are never touched.
const commentPrefix = "microute:"

const batchSize = 500

type RouterConfig struct {
	Address  string
	User     string
	Password string
}

type family struct {
	name string
	menu string
	is6  bool
}

var families = []family{
	{name: "ipv4", menu: "/ip/firewall/address-list"},
	{name: "ipv6", menu: "/ipv6/firewall/address-list", is6: true},
}

type listPrefix struct {
	List   string
	Prefix netip.Prefix
}

// routerEntry is an owned address-list entry as read from the router.
type routerEntry struct {
	ID      string
	Comment string
	Dynamic bool
	Props   map[string]string
}

type addOp struct {
	Prefix netip.Prefix
	Source Source
}

type updateOp struct {
	Source Source
	IDs    []string
}

type plan struct {
	Remove    []string
	Update    []updateOp
	Add       []addOp
	Unchanged int
}

// stats counts the outcome of applying a plan; Rejected are entries refused by RouterOS.
type stats struct {
	Removed, Updated, Added, Rejected int
	FirstReject                       error
}

func syncRouter(ctx context.Context, rc RouterConfig, results []SourceResult) error {
	c, err := dial(ctx, rc)
	if err != nil {
		return err
	}
	defer c.Close()

	propKeys := optionKeys(results)
	for _, f := range families {
		current, err := listOwned(c, f.menu, propKeys)
		if err != nil {
			return fmt.Errorf("%s: read entries: %w", f.name, err)
		}

		p := buildPlan(current, results, f.is6)
		st, err := apply(c, f.menu, p)
		if err != nil {
			return fmt.Errorf("%s: %w", f.name, err)
		}

		attrs := []any{"family", f.name, "removed", st.Removed, "updated", st.Updated, "added", st.Added, "unchanged", p.Unchanged}
		if st.Rejected > 0 {
			slog.Warn("address-list synced with rejected entries", append(attrs, "rejected", st.Rejected, "first_error", st.FirstReject)...)
		} else {
			slog.Info("address-list synced", attrs...)
		}
	}
	return nil
}

// dial connects to the RouterOS API; cancelling ctx aborts any blocked call on the connection.
func dial(ctx context.Context, rc RouterConfig) (*routeros.Client, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", rc.Address)
	if err != nil {
		return nil, fmt.Errorf("connect %s: %w", rc.Address, err)
	}
	context.AfterFunc(ctx, func() { conn.SetDeadline(time.Now()) })

	c, err := routeros.NewClient(conn)
	if err != nil {
		conn.Close()
		return nil, err
	}
	c.SetLogHandler(slog.Default().Handler())
	if err := c.Login(rc.User, rc.Password); err != nil {
		c.Close()
		return nil, fmt.Errorf("login: %w", err)
	}
	return c, nil
}

// optionKeys returns the extra option keys used by any source, to be read back from the router.
func optionKeys(results []SourceResult) []string {
	var keys []string
	for _, r := range results {
		keys = append(keys, r.Source.props()...)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

func listOwned(c *routeros.Client, menu string, propKeys []string) (map[listPrefix]routerEntry, error) {
	proplist := strings.Join(append([]string{".id", "list", "address", "comment", "dynamic"}, propKeys...), ",")
	reply, err := c.Run(menu+"/print", "=.proplist="+proplist)
	if err != nil {
		return nil, err
	}
	current := make(map[listPrefix]routerEntry)
	for _, s := range reply.Re {
		m := s.Map
		if !strings.HasPrefix(m["comment"], commentPrefix) {
			continue
		}
		p, ok := parsePrefix(m["address"])
		if !ok {
			continue
		}
		props := make(map[string]string, len(propKeys))
		for _, k := range propKeys {
			props[k] = m[k]
		}
		current[listPrefix{List: m["list"], Prefix: p}] = routerEntry{
			ID:      m[".id"],
			Comment: m["comment"],
			Dynamic: m["dynamic"] == "true",
			Props:   props,
		}
	}
	return current, nil
}

// ownerOf extracts the source name from an owned entry comment.
func ownerOf(comment string) string {
	name, _, _ := strings.Cut(strings.TrimPrefix(comment, commentPrefix), " ")
	return name
}

// buildPlan diffs owned router entries against fetched sources of one address family.
// Entries of failed sources are kept as is; a list+prefix claimed by several sources goes to the first one.
func buildPlan(current map[listPrefix]routerEntry, results []SourceResult, is6 bool) plan {
	keep := make(map[string]bool)
	for _, r := range results {
		if r.Err != nil {
			keep[r.Source.Name] = true
		}
	}

	claimed := make(map[listPrefix]bool)
	var p plan
	for _, r := range results {
		if r.Err != nil {
			continue
		}
		var ids []string
		for _, pfx := range r.Prefixes {
			if pfx.Addr().Is6() != is6 {
				continue
			}
			lp := listPrefix{List: r.Source.list(), Prefix: pfx}
			if claimed[lp] {
				continue
			}
			claimed[lp] = true

			cur, ok := current[lp]
			switch {
			case !ok:
				p.Add = append(p.Add, addOp{Prefix: pfx, Source: r.Source})
			case keep[ownerOf(cur.Comment)]:
				p.Unchanged++
			case needsRecreate(cur, r.Source):
				p.Remove = append(p.Remove, cur.ID)
				p.Add = append(p.Add, addOp{Prefix: pfx, Source: r.Source})
			case !needsUpdate(cur, r.Source):
				p.Unchanged++
			default:
				ids = append(ids, cur.ID)
			}
		}
		if len(ids) > 0 {
			p.Update = append(p.Update, updateOp{Source: r.Source, IDs: ids})
		}
	}

	for lp, cur := range current {
		if claimed[lp] {
			continue
		}
		if keep[ownerOf(cur.Comment)] {
			p.Unchanged++
		} else {
			p.Remove = append(p.Remove, cur.ID)
		}
	}
	slices.Sort(p.Remove)
	return p
}

// needsRecreate reports a dynamic entry that must become static: RouterOS cannot do that with set.
func needsRecreate(cur routerEntry, s Source) bool {
	return cur.Dynamic && s.Options["timeout"] == "" && normalize(s.Options["dynamic"]) != "true"
}

func needsUpdate(cur routerEntry, s Source) bool {
	if cur.Comment != s.comment() {
		return true
	}
	for _, k := range s.props() {
		// RouterOS reports the remaining time, and the timeout must be refreshed anyway.
		if k == "timeout" || normalize(cur.Props[k]) != normalize(s.Options[k]) {
			return true
		}
	}
	return false
}

// normalize maps option values to the form RouterOS API returns them in.
func normalize(v string) string {
	switch v = strings.ToLower(v); v {
	case "yes":
		return "true"
	case "no":
		return "false"
	}
	return v
}

// apply runs removals, updates and additions; rejected commands are counted, connection errors abort.
func apply(c *routeros.Client, menu string, p plan) (stats, error) {
	var st stats
	reject := func(err error, what string) error {
		var devErr *routeros.DeviceError
		if !errors.As(err, &devErr) {
			return err
		}
		st.Rejected++
		if st.FirstReject == nil {
			st.FirstReject = fmt.Errorf("%s: %w", what, err)
		}
		return nil
	}

	for batch := range slices.Chunk(p.Remove, batchSize) {
		if _, err := c.Run(menu+"/remove", "=.id="+strings.Join(batch, ",")); err != nil {
			return st, fmt.Errorf("remove entries: %w", err)
		}
		st.Removed += len(batch)
	}

	for _, u := range p.Update {
		for batch := range slices.Chunk(u.IDs, batchSize) {
			args := append([]string{menu + "/set", "=.id=" + strings.Join(batch, ","), "=comment=" + u.Source.comment()}, propArgs(u.Source)...)
			if _, err := c.RunArgs(args); err != nil {
				if err := reject(err, "update "+u.Source.Name); err != nil {
					return st, fmt.Errorf("update entries: %w", err)
				}
				continue
			}
			st.Updated += len(batch)
		}
	}

	for _, a := range p.Add {
		args := append([]string{
			menu + "/add",
			"=list=" + a.Source.list(),
			"=address=" + formatAddress(a.Prefix),
			"=comment=" + a.Source.comment(),
		}, propArgs(a.Source)...)
		if _, err := c.RunArgs(args); err != nil {
			if err := reject(err, a.Prefix.String()); err != nil {
				return st, fmt.Errorf("add entries: %w", err)
			}
			continue
		}
		st.Added++
	}
	return st, nil
}

func propArgs(s Source) []string {
	keys := s.props()
	args := make([]string, 0, len(keys))
	for _, k := range keys {
		args = append(args, "="+k+"="+s.Options[k])
	}
	return args
}

func formatAddress(p netip.Prefix) string {
	if p.IsSingleIP() && p.Addr().Is4() {
		return p.Addr().String()
	}
	return p.String()
}
