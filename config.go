package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"regexp"
	"time"

	"gopkg.in/yaml.v3"
)

const minInterval = time.Minute

var namePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

type Config struct {
	Interval time.Duration `yaml:"interval"`
	Sources  []Source      `yaml:"sources"`
}

type Source struct {
	Name      string   `yaml:"name"`
	List      string   `yaml:"list"`
	URL       string   `yaml:"url"`
	Addresses []string `yaml:"addresses"`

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

		if s.List == "" {
			return nil, fmt.Errorf("source %q: list is required", s.Name)
		}
		if s.URL == "" && len(s.Addresses) == 0 {
			return nil, fmt.Errorf("source %q: url or addresses is required", s.Name)
		}
		for _, a := range s.Addresses {
			p, ok := parsePrefix(a)
			if !ok {
				return nil, fmt.Errorf("source %q: invalid address %q", s.Name, a)
			}
			s.static = append(s.static, p)
		}
	}
	return &cfg, nil
}

func (s Source) comment() string { return commentPrefix + s.Name }
