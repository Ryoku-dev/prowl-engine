package companion

import (
	"os"
	"path/filepath"
)

// ModelsHome returns the directory holding installed companion models,
// honoring XDG_DATA_HOME and falling back to ~/.local/share, the same layout as
// the global docs cache. PROWL_MODELS_HOME overrides the whole path (tests and
// air-gapped installs that keep models on another volume).
func ModelsHome() (string, error) {
	if override := os.Getenv("PROWL_MODELS_HOME"); override != "" {
		return filepath.Abs(override)
	}
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "prowl-agent", "models"), nil
}

// installDir is where a catalog model installs under home. Catalog names are
// fixed identifiers, never user input, so they are safe path components.
func installDir(home, name string) string {
	return filepath.Join(home, name)
}
