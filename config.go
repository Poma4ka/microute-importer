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

// Address families a source may be limited to.
const (
	familyAll  = "all"
	familyIPv4 = "ipv4"
	familyIPv6 = "ipv6"
)

var (
	namePattern   = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	optionPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// reservedOptions are entry properties controlled by the service.
var reservedOptions = map[string]bool{"address": true, "numbers": true}

type Config struct {
	Interval time.Duration `yaml:"interval"`
	Sources  []Source      `yaml:"sources"`
}

type Source struct {
	Name      string            `yaml:"name"`
	URL       string            `yaml:"url"`
	Addresses []string          `yaml:"addresses"`
	Family    string            `yaml:"family"`
	Options   map[string]string `yaml:"options"`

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
	if len(cfg.Sources) == 0 {
		return nil, errors.New("no sources defined")
	}

	seen := make(map[string]bool, len(cfg.Sources))
	for i := range cfg.Sources {
		s := &cfg.Sources[i]
		if !namePattern.MatchString(s.Name) {
			return nil, fmt.Errorf("source #%d: name %q must match %s", i+1, s.Name, namePattern)
		}
		if seen[s.Name] {
			return nil, fmt.Errorf("source %q: duplicate name", s.Name)
		}
		seen[s.Name] = true

		if err := s.validate(); err != nil {
			return nil, fmt.Errorf("source %q: %w", s.Name, err)
		}
	}
	return &cfg, nil
}

func (s *Source) validate() error {
	if s.URL == "" && len(s.Addresses) == 0 {
		return errors.New("url or addresses is required")
	}
	if s.Options["list"] == "" {
		return errors.New("options.list is required")
	}
	for k := range s.Options {
		if !optionPattern.MatchString(k) || reservedOptions[k] {
			return fmt.Errorf("option %q is not allowed", k)
		}
	}

	switch s.Family {
	case "":
		s.Family = familyAll
	case familyAll, familyIPv4, familyIPv6:
	default:
		return fmt.Errorf("family must be %s, %s or %s", familyAll, familyIPv4, familyIPv6)
	}

	for _, a := range s.Addresses {
		p, ok := parsePrefix(a)
		if !ok {
			return fmt.Errorf("invalid address %q", a)
		}
		if !s.allows(p) {
			return fmt.Errorf("address %q does not match family %s", a, s.Family)
		}
		s.static = append(s.static, p)
	}
	return nil
}

func (s Source) allows(p netip.Prefix) bool {
	switch s.Family {
	case familyIPv4:
		return p.Addr().Is4()
	case familyIPv6:
		return p.Addr().Is6()
	default:
		return true
	}
}

func (s Source) list() string { return s.Options["list"] }

// comment is the ownership marker "microute:<name>", followed by options.comment if set.
func (s Source) comment() string {
	if c := s.Options["comment"]; c != "" {
		return commentPrefix + s.Name + " " + c
	}
	return commentPrefix + s.Name
}

// props returns the options applied to entries besides list and comment, sorted by key.
func (s Source) props() []string {
	keys := slices.Sorted(maps.Keys(s.Options))
	return slices.DeleteFunc(keys, func(k string) bool { return k == "list" || k == "comment" })
}
