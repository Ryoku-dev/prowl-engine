package store

import (
	"encoding/json"
	"fmt"

	"github.com/neur0map/prowl/internal/gomod"
)

// GoModules returns the indexed module boundaries, or nil for a legacy index.
func (s *Store) GoModules() (gomod.Modules, error) {
	raw, err := s.GetMeta("go_modules")
	if err != nil || raw == "" {
		return nil, err
	}
	var modules gomod.Modules
	if err := json.Unmarshal([]byte(raw), &modules); err != nil || modules == nil {
		return nil, fmt.Errorf("invalid indexed Go module metadata")
	}
	return modules, nil
}

func (s *Store) GoBuildFiles() (map[string]gomod.BuildFile, error) {
	raw, err := s.GetMeta("go_build_context")
	if err != nil || raw == "" {
		return nil, err
	}
	var files map[string]gomod.BuildFile
	if err := json.Unmarshal([]byte(raw), &files); err != nil || files == nil {
		return nil, fmt.Errorf("invalid indexed Go build metadata")
	}
	return files, nil
}
