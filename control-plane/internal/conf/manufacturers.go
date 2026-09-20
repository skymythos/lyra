package conf

import (
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// ManufacturerEntry is one dictionary entry of configs/manufacturers.yaml:
// name patterns and upstream id prefixes that credit models to a
// manufacturer, plus the console logo asset.
type ManufacturerEntry struct {
	Key      string   `json:"key" yaml:"key"`
	Logo     string   `json:"logo,omitempty" yaml:"logo"`
	Prefixes []string `json:"prefixes,omitempty" yaml:"prefixes"`
	Patterns []string `json:"patterns,omitempty" yaml:"patterns"`
}

// ManufacturersCatalog is the root of configs/manufacturers.yaml.
type ManufacturersCatalog struct {
	Manufacturers []ManufacturerEntry `json:"manufacturers" yaml:"manufacturers"`
}

var manufacturerKeyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 .-]{0,63}$`)

// LoadManufacturers reads and validates the manufacturer dictionary.
// Structural problems (duplicate keys, malformed URLs, invalid globs)
// fail startup so a broken file cannot silently disable inference.
func LoadManufacturers(path string) (*ManufacturersCatalog, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read manufacturers: %w", err)
	}
	var catalog ManufacturersCatalog
	if err := yaml.Unmarshal(raw, &catalog); err != nil {
		return nil, fmt.Errorf("parse manufacturers: %w", err)
	}
	if err := catalog.validate(); err != nil {
		return nil, err
	}
	return &catalog, nil
}

func (c *ManufacturersCatalog) validate() error {
	seen := map[string]bool{}
	for i := range c.Manufacturers {
		entry := &c.Manufacturers[i]
		if !manufacturerKeyPattern.MatchString(entry.Key) {
			return fmt.Errorf("manufacturer %d: key %q must be letters, digits, spaces, dots or dashes, up to 64 chars", i, entry.Key)
		}
		if seen[entry.Key] {
			return fmt.Errorf("manufacturer %q: duplicate key", entry.Key)
		}
		seen[entry.Key] = true
		// Logos are console-static asset paths (/images/...); absolute URLs
		// are rejected so the dictionary cannot point clients at
		// third-party hosts.
		if entry.Logo != "" {
			if !strings.HasPrefix(entry.Logo, "/") {
				return fmt.Errorf("manufacturer %q: logo must be a site-relative path starting with /", entry.Key)
			}
			if _, err := url.Parse(entry.Logo); err != nil {
				return fmt.Errorf("manufacturer %q: logo %q is not a valid path", entry.Key, entry.Logo)
			}
		}
		for _, list := range [][]string{entry.Prefixes, entry.Patterns} {
			for _, value := range list {
				if strings.TrimSpace(value) == "" {
					return fmt.Errorf("manufacturer %q: prefixes and patterns must be non-empty strings", entry.Key)
				}
			}
		}
		for _, prefix := range entry.Prefixes {
			if strings.ToLower(prefix) != prefix || !strings.HasSuffix(prefix, "/") {
				return fmt.Errorf("manufacturer %q: prefix %q must be lowercase and end with a slash", entry.Key, prefix)
			}
		}
	}
	return nil
}
