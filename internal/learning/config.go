package learning

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/neur0map/prowl/internal/boundedio"
)

func DefaultConfig() Config {
	return Config{Enabled: true, MaxRecords: 2000, RetentionDays: 90, QueryThreshold: 2}
}

func normalizeConfig(config Config) (Config, error) {
	defaults := DefaultConfig()
	if config.MaxRecords == 0 {
		config.MaxRecords = defaults.MaxRecords
	}
	if config.RetentionDays == 0 {
		config.RetentionDays = defaults.RetentionDays
	}
	if config.QueryThreshold == 0 {
		config.QueryThreshold = defaults.QueryThreshold
	}
	if config.MaxRecords < 1 || config.MaxRecords > 20000 || config.RetentionDays < 1 || config.RetentionDays > 3650 || config.QueryThreshold < 2 || config.QueryThreshold > 20 {
		return Config{}, errors.New("invalid learning limits")
	}
	return config, nil
}

// LoadConfigContext reads only an explicitly supplied local settings file. A
// missing file or parent uses defaults without creating legacy settings/state.
func LoadConfigContext(ctx context.Context, path string) (Config, error) {
	if err := ctx.Err(); err != nil {
		return Config{}, err
	}
	config := DefaultConfig()
	if path != "" {
		parent, err := os.OpenRoot(filepath.Dir(path))
		if err != nil && !os.IsNotExist(err) {
			return Config{}, err
		}
		if err == nil {
			defer parent.Close()
			file, err := boundedio.OpenRegular(parent, filepath.Base(path))
			if err != nil && !os.IsNotExist(err) {
				return Config{}, err
			}
			if err == nil {
				data, readErr := io.ReadAll(io.LimitReader(file, 65537))
				file.Close()
				if readErr != nil {
					return Config{}, readErr
				}
				if len(data) > 65536 {
					return Config{}, errors.New("learning config exceeds 64 KiB")
				}
				metadata, err := toml.Decode(string(data), &config)
				if err != nil {
					return Config{}, errors.New("invalid learning config")
				}
				if len(metadata.Undecoded()) > 0 {
					return Config{}, fmt.Errorf("unknown learning setting %s", metadata.Undecoded()[0])
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return Config{}, err
	}
	if value := strings.ToLower(os.Getenv("PROWL_LEARNING")); value == "off" || value == "0" || value == "false" {
		config.Enabled = false
	}
	// Explicit zero values in an existing config remain invalid, as before.
	if config.MaxRecords == 0 || config.RetentionDays == 0 || config.QueryThreshold == 0 {
		return Config{}, errors.New("invalid learning limits")
	}
	return normalizeConfig(config)
}

// StableScope is opaque owner identity, independent of source path changes.
func StableScope(projectID, worktreeID string) string {
	if projectID == "" || worktreeID == "" {
		return ""
	}
	return projectID + "/" + worktreeID
}

// RecordID derives a valid local ID. Supply a session only for private topics;
// project navigation observations intentionally aggregate across sessions.
func RecordID(scope, topicKey, session string) string {
	key := scope + "\x00" + normalized(topicKey)
	if session != "" {
		key += "\x00session\x00" + session
	}
	return "auto_" + digest(key)
}

func ValidRecordID(id string) bool { return validID(id) }
