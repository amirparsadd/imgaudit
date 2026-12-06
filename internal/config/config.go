// Package config loads the optional .imgaudit.yaml configuration file.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// Config mirrors the command-line flags. Pointer fields distinguish "unset"
// from a zero value.
type Config struct {
	Platforms    []string `yaml:"platforms"`
	MaxAge       *int     `yaml:"max-age"`
	EOLWarnDays  *int     `yaml:"eol-warn-days"`
	FailOn       string   `yaml:"fail-on"`
	Offline      *bool    `yaml:"offline"`
	Ignore       []string `yaml:"ignore"`
	IgnoreImages []string `yaml:"ignore-images"`
	Exclude      []string `yaml:"exclude"`
}

var names = []string{".imgaudit.yaml", ".imgaudit.yml"}

// Load reads explicit if non-empty, otherwise looks for .imgaudit.yaml or
// .imgaudit.yml in dir. It returns the config and the path it came from
// ("" when no file was found).
func Load(dir, explicit string) (Config, string, error) {
	var candidates []string
	if explicit != "" {
		candidates = []string{explicit}
	} else {
		for _, n := range names {
			candidates = append(candidates, filepath.Join(dir, n))
		}
	}
	for _, p := range candidates {
		data, err := os.ReadFile(p)
		if errors.Is(err, os.ErrNotExist) {
			if explicit != "" {
				return Config{}, "", err
			}
			continue
		}
		if err != nil {
			return Config{}, "", err
		}
		var cfg Config
		dec := yaml.NewDecoder(bytes.NewReader(data))
		dec.KnownFields(true)
		if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
			return Config{}, "", fmt.Errorf("%s: %w", p, err)
		}
		return cfg, p, nil
	}
	return Config{}, "", nil
}
