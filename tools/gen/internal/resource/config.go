package resource

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// ConfigPath is the generator settings file.
const ConfigPath = "gen.yaml"

// Config is gen.yaml.
type Config struct {
	// DefaultStore is used when --store is omitted.
	DefaultStore Store `yaml:"default_store"`
}

// LoadConfig reads root/gen.yaml. Unknown keys are errors. A missing file
// means the defaults (default_store: pg).
func LoadConfig(root string) (Config, error) {
	cfg := Config{DefaultStore: StorePG}
	src, err := os.ReadFile(filepath.Join(root, ConfigPath))
	if errors.Is(err, fs.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(src))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return cfg, fmt.Errorf("%s: %w", ConfigPath, err)
	}
	switch cfg.DefaultStore {
	case StorePG, StoreDynamo:
	default:
		return cfg, fmt.Errorf("%s: default_store: %q must be pg or dynamo", ConfigPath, cfg.DefaultStore)
	}
	return cfg, nil
}
