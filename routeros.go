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

// progressInterval is how often progress of long additions is logged.
const progressInterval = 10 * time.Second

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

type removeOp struct {
	ID    string
	Owner string
}

type updateOp struct {
	List List
	IDs  []string
}

type addOp struct {
	Prefix netip.Prefix
	List   List
}

type plan struct {
	Remove     []removeOp
	Update     []updateOp
	Add        []addOp
	Unchanged  map[string]int // by list name
	Duplicates map[string]int // prefixes already claimed by an earlier list, by list name
}

func (p plan) updates() int {
	n := 0
	for _, u := range p.Update {
		n += len(u.IDs)
	}
	return n
}

// Stats is the outcome for one list; Rejected counts commands refused by RouterOS.
type Stats struct {
	Added, Updated, Removed, Unchanged, Duplicates, Rejected int
	FirstReject                                              error
}

func (s *Stats) reject(err error) {
	s.Rejected++
	if s.FirstReject == nil {
		s.FirstReject = err
	}
}

// syncRouter applies the results to both address-list menus and returns stats by list name,
// including lists that are no longer configured but still own entries.
func syncRouter(ctx context.Context, rc RouterConfig, results []ListResult) (map[string]*Stats, error) {
	c, err := dial(ctx, rc)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	slog.Info("connected to router", "address", rc.Address)

	stats := make(map[string]*Stats)
	propKeys := propKeys(results)
	for _, f := range families {
		current, err := listOwned(c, f.menu, propKeys)
		if err != nil {
			return nil, fmt.Errorf("%s: read entries: %w", f.name, err)
		}
		p := buildPlan(current, results, f.is6)
		if n := p.updates(); len(p.Remove)+n+len(p.Add) > 0 {
			slog.Info("applying changes", "family", f.name, "owned", len(current),
				"remove", len(p.Remove), "update", n, "add", len(p.Add))
		}
		if err := apply(c, f, p, stats); err != nil {
			return nil, fmt.Errorf("%s: %w", f.name, err)
		}
	}
	return stats, nil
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

// propKeys returns the extra property keys used by any list, to be read back from the router.
func propKeys(results []ListResult) []string {
	var keys []string
	for _, r := range results {
		keys = append(keys, r.List.extraProps()...)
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

// ownerOf extracts the list name from an owned entry comment.
func ownerOf(comment string) string {
	name, _, _ := strings.Cut(strings.TrimPrefix(comment, commentPrefix), " ")
	return name
}

// buildPlan diffs owned router entries against fetched lists of one address family.
// Entries of failed lists are kept as is; a list+prefix claimed by several lists goes to the first one.
func buildPlan(current map[listPrefix]routerEntry, results []ListResult, is6 bool) plan {
	keep := make(map[string]bool)
	for _, r := range results {
		if r.Err != nil {
			keep[r.List.Name] = true
		}
	}

	claimed := make(map[listPrefix]bool)
	p := plan{Unchanged: make(map[string]int), Duplicates: make(map[string]int)}
	for _, r := range results {
		if r.Err != nil {
			continue
		}
		var ids []string
		for _, pfx := range r.Prefixes {
			if pfx.Addr().Is6() != is6 {
				continue
			}
			lp := listPrefix{List: r.List.target(), Prefix: pfx}
			if claimed[lp] {
				p.Duplicates[r.List.Name]++
				continue
			}
			claimed[lp] = true

			cur, ok := current[lp]
			switch owner := ownerOf(cur.Comment); {
			case !ok:
				p.Add = append(p.Add, addOp{Prefix: pfx, List: r.List})
			case keep[owner]:
				p.Unchanged[owner]++
			case needsRecreate(cur, r.List):
				p.Remove = append(p.Remove, removeOp{ID: cur.ID, Owner: owner})
				p.Add = append(p.Add, addOp{Prefix: pfx, List: r.List})
			case !needsUpdate(cur, r.List):
				p.Unchanged[owner]++
			default:
				ids = append(ids, cur.ID)
			}
		}
		if len(ids) > 0 {
			p.Update = append(p.Update, updateOp{List: r.List, IDs: ids})
		}
	}

	for lp, cur := range current {
		if claimed[lp] {
			continue
		}
		if owner := ownerOf(cur.Comment); keep[owner] {
			p.Unchanged[owner]++
		} else {
			p.Remove = append(p.Remove, removeOp{ID: cur.ID, Owner: owner})
		}
	}
	slices.SortFunc(p.Remove, func(a, b removeOp) int { return strings.Compare(a.ID, b.ID) })
	return p
}

// needsRecreate reports a dynamic entry that must become static: RouterOS cannot do that with set.
func needsRecreate(cur routerEntry, l List) bool {
	return cur.Dynamic && l.Props["timeout"] == "" && normalize(l.Props["dynamic"]) != "true"
}

func needsUpdate(cur routerEntry, l List) bool {
	if cur.Comment != l.comment() {
		return true
	}
	for _, k := range l.extraProps() {
		// RouterOS reports the remaining time, and the timeout must be refreshed anyway.
		if k == "timeout" || normalize(cur.Props[k]) != normalize(l.Props[k]) {
			return true
		}
	}
	return false
}

// normalize maps property values to the form RouterOS API returns them in.
func normalize(v string) string {
	switch v = strings.ToLower(v); v {
	case "yes":
		return "true"
	case "no":
		return "false"
	}
	return v
}

// apply runs removals, updates and additions and accumulates stats by list name.
// Commands refused by RouterOS are counted as rejected; connection errors abort.
func apply(c *routeros.Client, f family, p plan, stats map[string]*Stats) error {
	menu := f.menu
	get := func(name string) *Stats {
		if stats[name] == nil {
			stats[name] = &Stats{}
		}
		return stats[name]
	}
	isDeviceErr := func(err error) bool {
		var devErr *routeros.DeviceError
		return errors.As(err, &devErr)
	}

	for name, n := range p.Unchanged {
		get(name).Unchanged += n
	}
	for name, n := range p.Duplicates {
		get(name).Duplicates += n
	}

	for batch := range slices.Chunk(p.Remove, batchSize) {
		ids := make([]string, len(batch))
		for i, r := range batch {
			ids[i] = r.ID
		}
		if _, err := c.Run(menu+"/remove", "=.id="+strings.Join(ids, ",")); err != nil {
			return fmt.Errorf("remove entries: %w", err)
		}
		for _, r := range batch {
			get(r.Owner).Removed++
		}
	}

	for _, u := range p.Update {
		st := get(u.List.Name)
		for batch := range slices.Chunk(u.IDs, batchSize) {
			args := append([]string{menu + "/set", "=.id=" + strings.Join(batch, ","), "=comment=" + u.List.comment()}, propArgs(u.List)...)
			if _, err := c.RunArgs(args); err != nil {
				if !isDeviceErr(err) {
					return fmt.Errorf("update entries: %w", err)
				}
				st.reject(fmt.Errorf("update: %w", err))
				continue
			}
			st.Updated += len(batch)
		}
	}

	lastLog := time.Now()
	for i, a := range p.Add {
		if time.Since(lastLog) >= progressInterval {
			slog.Info("adding entries", "family", f.name, "done", i, "total", len(p.Add))
			lastLog = time.Now()
		}
		st := get(a.List.Name)
		args := append([]string{
			menu + "/add",
			"=list=" + a.List.target(),
			"=address=" + formatAddress(a.Prefix),
			"=comment=" + a.List.comment(),
		}, propArgs(a.List)...)
		if _, err := c.RunArgs(args); err != nil {
			if !isDeviceErr(err) {
				return fmt.Errorf("add entries: %w", err)
			}
			st.reject(fmt.Errorf("%s: %w", a.Prefix, err))
			continue
		}
		st.Added++
	}
	return nil
}

func propArgs(l List) []string {
	keys := l.extraProps()
	args := make([]string, 0, len(keys))
	for _, k := range keys {
		args = append(args, "="+k+"="+l.Props[k])
	}
	return args
}

func formatAddress(p netip.Prefix) string {
	if p.IsSingleIP() && p.Addr().Is4() {
		return p.Addr().String()
	}
	return p.String()
}
