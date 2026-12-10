// Package paths names every file and directory Hyakki reads or writes. Nothing
// else in Hyakki spells a path; tests and sandboxes move all of them with the
// XDG variables.
package paths

import (
	"os"
	"path/filepath"
)

// Home is the user's home directory.
func Home() string {
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}

func xdg(env, fallback string) string {
	if v := os.Getenv(env); v != "" && filepath.IsAbs(v) {
		return v
	}
	return filepath.Join(Home(), fallback)
}

// ConfigHome is $XDG_CONFIG_HOME.
func ConfigHome() string { return xdg("XDG_CONFIG_HOME", ".config") }

// StateHome is $XDG_STATE_HOME.
func StateHome() string { return xdg("XDG_STATE_HOME", ".local/state") }

// DataHome is $XDG_DATA_HOME.
func DataHome() string { return xdg("XDG_DATA_HOME", ".local/share") }

// CacheHome is $XDG_CACHE_HOME.
func CacheHome() string { return xdg("XDG_CACHE_HOME", ".cache") }

// StateDir holds sessions, the key store and the index registry.
func StateDir() string { return filepath.Join(StateHome(), "hyakki") }

// IndexRegistry lists the registered indexes.
func IndexRegistry() string { return filepath.Join(StateDir(), "indexes.json") }

// CacheDir holds derived data that can be rebuilt.
func CacheDir() string { return filepath.Join(CacheHome(), "hyakki") }

// IndexDir is one index's directory.
func IndexDir(id string) string { return filepath.Join(CacheDir(), "index", id) }

// SystemConfig is Hyakki's system-wide configuration directory.
func SystemConfig() string { return "/etc/hyakki" }

// VaultDir is the Ryoku vault, owned by Ryoku core.
func VaultDir() string { return filepath.Join(DataHome(), "ryoku", "vault") }

// SystemShare is the shipped Hyakki data root.
func SystemShare() string { return "/usr/share/hyakki" }

// EnsureDir creates dir and its parents with mode 0700.
func EnsureDir(dir string) error { return os.MkdirAll(dir, 0o700) }
