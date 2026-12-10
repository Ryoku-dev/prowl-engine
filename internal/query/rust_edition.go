package query

import (
	"path"

	"github.com/BurntSushi/toml"
)

// An inherited or unrecognized edition needs its workspace context before
// interpreting bare use paths in nested modules.
func rustManifestEdition(text string) string {
	var m struct {
		Package map[string]any `toml:"package"`
	}
	if _, err := toml.Decode(text, &m); err != nil || m.Package == nil {
		return ""
	}
	value, ok := m.Package["edition"]
	if !ok {
		return "2015"
	}
	edition, _ := value.(string)
	switch edition {
	case "2015", "2018", "2021", "2024":
		return edition
	}
	return ""
}

func rustResolvedManifestEdition(manifest, text string, source func(string) (string, bool, error)) (string, error) {
	if edition := rustManifestEdition(text); edition != "" {
		return edition, nil
	}
	var m struct {
		Package struct {
			Edition map[string]any `toml:"edition"`
		} `toml:"package"`
	}
	if _, err := toml.Decode(text, &m); err != nil || m.Package.Edition["workspace"] != true {
		return "", nil
	}
	for dir := path.Dir(manifest); ; dir = path.Dir(dir) {
		workspace, complete, err := source(path.Join(dir, "Cargo.toml"))
		if err != nil {
			return "", err
		}
		if complete {
			var w struct {
				Workspace struct {
					Package struct {
						Edition string `toml:"edition"`
					} `toml:"package"`
				} `toml:"workspace"`
			}
			meta, err := toml.Decode(workspace, &w)
			if err == nil && meta.IsDefined("workspace") {
				switch w.Workspace.Package.Edition {
				case "2015", "2018", "2021", "2024":
					return w.Workspace.Package.Edition, nil
				}
				return "", nil
			}
		}
		if dir == "." || dir == "/" {
			return "", nil
		}
	}
}
