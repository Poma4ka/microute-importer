package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/go-routeros/routeros/v3"
)

// commentPrefix marks entries owned by the service; entries without it are never touched.
const commentPrefix = "microute:"

const removeBatch = 500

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

type entry struct {
	List    string
	Prefix  netip.Prefix
	Comment string
}

type listPrefix struct {
	List   string
	Prefix netip.Prefix
}

type plan struct {
	Remove []string // RouterOS .id values
	Add    []entry
}

func syncRouter(ctx context.Context, rc RouterConfig, results []SourceResult) error {
	c, err := dial(ctx, rc)
	if err != nil {
		return err
	}
	defer c.Close()

	for _, f := range families {
		current, err := listOwned(c, f.menu)
		if err != nil {
			return fmt.Errorf("%s: read entries: %w", f.name, err)
		}

		p := buildPlan(current, results, f.is6)
		if err := removeEntries(c, f.menu, p.Remove); err != nil {
			return fmt.Errorf("%s: remove entries: %w", f.name, err)
		}
		added, failed, firstFail, err := addEntries(c, f.menu, p.Add)
		if err != nil {
			return fmt.Errorf("%s: add entries: %w", f.name, err)
		}

		attrs := []any{"family", f.name, "removed", len(p.Remove), "added", added, "unchanged", len(current) - len(p.Remove)}
		if failed > 0 {
			slog.Warn("address-list synced with rejected entries", append(attrs, "rejected", failed, "first_error", firstFail)...)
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

func listOwned(c *routeros.Client, menu string) (map[entry]string, error) {
	reply, err := c.Run(menu+"/print", "=.proplist=.id,list,address,comment")
	if err != nil {
		return nil, err
	}
	current := make(map[entry]string)
	for _, s := range reply.Re {
		m := s.Map
		if !strings.HasPrefix(m["comment"], commentPrefix) {
			continue
		}
		p, _ := parsePrefix(m["address"])
		current[entry{List: m["list"], Prefix: p, Comment: m["comment"]}] = m[".id"]
	}
	return current, nil
}

// buildPlan diffs owned router entries against fetched sources of one address family.
// Entries of failed sources are kept; a list+prefix claimed by several sources goes to the first one.
func buildPlan(current map[entry]string, results []SourceResult, is6 bool) plan {
	keep := make(map[string]bool)
	desired := make(map[entry]bool)
	claimed := make(map[listPrefix]bool)
	var p plan

	for _, r := range results {
		comment := r.Source.comment()
		if r.Err != nil {
			keep[comment] = true
			continue
		}
		for _, pfx := range r.Prefixes {
			if pfx.Addr().Is6() != is6 {
				continue
			}
			lp := listPrefix{List: r.Source.List, Prefix: pfx}
			if claimed[lp] {
				continue
			}
			claimed[lp] = true

			e := entry{List: r.Source.List, Prefix: pfx, Comment: comment}
			desired[e] = true
			if _, ok := current[e]; !ok {
				p.Add = append(p.Add, e)
			}
		}
	}

	for e, id := range current {
		if !desired[e] && !keep[e.Comment] {
			p.Remove = append(p.Remove, id)
		}
	}
	sort.Strings(p.Remove)
	return p
}

func removeEntries(c *routeros.Client, menu string, ids []string) error {
	for start := 0; start < len(ids); start += removeBatch {
		batch := ids[start:min(start+removeBatch, len(ids))]
		if _, err := c.Run(menu+"/remove", "=.id="+strings.Join(batch, ",")); err != nil {
			return err
		}
	}
	return nil
}

// addEntries adds entries one by one: a rejected entry (e.g. a manual duplicate) is counted
// and skipped, while a connection error aborts the run.
func addEntries(c *routeros.Client, menu string, entries []entry) (added, failed int, firstFail, err error) {
	for _, e := range entries {
		_, runErr := c.Run(menu+"/add",
			"=list="+e.List,
			"=address="+formatAddress(e.Prefix),
			"=comment="+e.Comment,
		)
		var devErr *routeros.DeviceError
		switch {
		case runErr == nil:
			added++
		case errors.As(runErr, &devErr):
			failed++
			if firstFail == nil {
				firstFail = fmt.Errorf("%s: %w", e.Prefix, runErr)
			}
		default:
			return added, failed, firstFail, runErr
		}
	}
	return added, failed, firstFail, nil
}

func formatAddress(p netip.Prefix) string {
	if p.IsSingleIP() && p.Addr().Is4() {
		return p.Addr().String()
	}
	return p.String()
}
