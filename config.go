package main

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"time"

	"gopkg.in/yaml.v3"
)

const minInterval = time.Minute

// Address families the service may be limited to.
const (
	familyAll  = "all"
	familyIPv4 = "ipv4"
	familyIPv6 = "ipv6"
)

var (
	namePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	propPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// reservedProps are entry properties controlled by the service.
var reservedProps = map[string]bool{"address": true, "numbers": true, "family": true}

type Config struct {
	Interval time.Duration `yaml:"interval"`
	Family   string        `yaml:"family"`
	Lists    []List        `yaml:"lists"`
}

// List describes one address-list source. Keys other than name, url and addresses
// are address-list entry properties passed to RouterOS as is.
type List struct {
	Name      string            `yaml:"name"`
	URL       string            `yaml:"url"`
	Addresses []string          `yaml:"addresses"`
	Props     map[string]string `yaml:",inline"`

	family string
	static []netip.Prefix
}

func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseConfig(data)
}

func parseConfig(data []byte) (*Config, error) {
	var cfg Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		return nil, err
	}

	if cfg.Interval < minInterval {
		return nil, fmt.Errorf("interval must be at least %s", minInterval)
	}
	switch cfg.Family {
	case "":
		cfg.Family = familyAll
	case familyAll, familyIPv4, familyIPv6:
	default:
		return nil, fmt.Errorf("family must be %s, %s or %s", familyAll, familyIPv4, familyIPv6)
	}
	if len(cfg.Lists) == 0 {
		return nil, errors.New("no lists defined")
	}

	seen := make(map[string]bool, len(cfg.Lists))
	for i := range cfg.Lists {
		l := &cfg.Lists[i]
		if !namePattern.MatchString(l.Name) {
			return nil, fmt.Errorf("list #%d: name %q must match %s", i+1, l.Name, namePattern)
		}
		if seen[l.Name] {
			return nil, fmt.Errorf("list %q: duplicate name", l.Name)
		}
		seen[l.Name] = true

		l.family = cfg.Family
		if err := l.validate(); err != nil {
			return nil, fmt.Errorf("list %q: %w", l.Name, err)
		}
	}
	return &cfg, nil
}

func (l *List) validate() error {
	if l.URL == "" && len(l.Addresses) == 0 {
		return errors.New("url or addresses is required")
	}
	if l.Props["list"] == "" {
		return errors.New("list is required")
	}
	for k := range l.Props {
		if !propPattern.MatchString(k) || reservedProps[k] {
			return fmt.Errorf("property %q is not allowed", k)
		}
	}

	for _, a := range l.Addresses {
		p, ok := parsePrefix(a)
		if !ok {
			return fmt.Errorf("invalid address %q", a)
		}
		if !l.allows(p) {
			return fmt.Errorf("address %q does not match family %s", a, l.family)
		}
		l.static = append(l.static, p)
	}
	return nil
}

func (l List) allows(p netip.Prefix) bool {
	switch l.family {
	case familyIPv4:
		return p.Addr().Is4()
	case familyIPv6:
		return p.Addr().Is6()
	default:
		return true
	}
}

// target is the RouterOS address-list name.
func (l List) target() string { return l.Props["list"] }

// comment is the ownership marker "microute:<name>", followed by the configured comment if set.
func (l List) comment() string {
	if c := l.Props["comment"]; c != "" {
		return commentPrefix + l.Name + " " + c
	}
	return commentPrefix + l.Name
}

// extraProps returns the entry properties besides list and comment, sorted by key.
func (l List) extraProps() []string {
	keys := slices.Sorted(maps.Keys(l.Props))
	return slices.DeleteFunc(keys, func(k string) bool { return k == "list" || k == "comment" })
}
