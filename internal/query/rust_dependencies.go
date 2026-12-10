package query

import (
	"path"
	"strings"

	"github.com/BurntSushi/toml"
)

// rustPathDependencyNames identifies direct local dependencies in the supplied build context.
func rustPathDependencyNames(callerManifest, targetManifest, root string, source func(string) (string, bool, error), features []string, known bool, cfg map[string]bool) ([]string, bool, error) {
	text, complete, err := source(callerManifest)
	if err != nil || !complete {
		return nil, !complete, err
	}
	var cargo struct {
		Dependencies      map[string]any      `toml:"dependencies"`
		DevDependencies   map[string]any      `toml:"dev-dependencies"`
		BuildDependencies map[string]any      `toml:"build-dependencies"`
		Features          map[string][]string `toml:"features"`
		Target            map[string]struct {
			Dependencies      map[string]any `toml:"dependencies"`
			DevDependencies   map[string]any `toml:"dev-dependencies"`
			BuildDependencies map[string]any `toml:"build-dependencies"`
		} `toml:"target"`
	}
	if _, err := toml.Decode(text, &cargo); err != nil {
		return nil, true, nil
	}
	type group struct {
		deps    map[string]any
		active  bool
		certain bool
	}
	devRoot := strings.Contains("/"+root, "/examples/") || strings.Contains("/"+root, "/tests/") || strings.Contains("/"+root, "/benches/")
	groups := []group{{cargo.Dependencies, true, true}, {cargo.DevDependencies, devRoot, devRoot}, {cargo.BuildDependencies, false, false}}
	for cond, target := range cargo.Target {
		active, certain := false, false
		if strings.HasPrefix(cond, "cfg(") {
			_, active, certain = rustCfgFeatureValue("#["+cond+"]", nil, false, cfg)
		}
		groups = append(groups, group{target.Dependencies, active, certain}, group{target.DevDependencies, active && devRoot, certain && devRoot}, group{target.BuildDependencies, false, false})
	}
	var names []string
	limited := false
	for _, g := range groups {
		for name, raw := range g.deps {
			spec, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			localOptional, _ := spec["optional"].(bool)
			base := path.Dir(callerManifest)
			if inherited, _ := spec["workspace"].(bool); inherited {
				found := false
				for dir := base; ; dir = path.Dir(dir) {
					workspaceText, complete, err := source(path.Join(dir, "Cargo.toml"))
					if err != nil {
						return nil, true, err
					}
					if complete {
						var workspace struct {
							Workspace struct {
								Dependencies map[string]any `toml:"dependencies"`
							} `toml:"workspace"`
						}
						meta, err := toml.Decode(workspaceText, &workspace)
						if err == nil && meta.IsDefined("workspace") {
							if inheritedSpec, ok := workspace.Workspace.Dependencies[name].(map[string]any); ok {
								spec, base, found = inheritedSpec, dir, true
							}
							break
						}
					}
					if dir == "." || dir == "/" {
						break
					}
				}
				if !found {
					limited = true
					continue
				}
			}
			rel, ok := spec["path"].(string)
			if !ok || rel == "" || path.IsAbs(rel) || strings.ContainsAny(rel, "\\\x00") {
				continue
			}
			if path.Join(base, rel, "Cargo.toml") != targetManifest {
				continue
			}
			if !g.certain {
				limited = true
				continue
			}
			if !g.active {
				continue
			}
			optional, _ := spec["optional"].(bool)
			if optional || localOptional {
				if !known {
					limited = true
					continue
				}
				if !rustOptionalDependencyActive(name, features, cargo.Features) {
					continue
				}
			}
			// Cargo exposes the library target's name unless the dependency was
			// explicitly renamed in the consuming manifest.
			targetText, complete, err := source(targetManifest)
			if err != nil {
				return nil, true, err
			}
			var target struct {
				Package struct {
					Name string `toml:"name"`
				} `toml:"package"`
				Lib struct {
					Name string `toml:"name"`
				} `toml:"lib"`
			}
			if !complete {
				limited = true
				continue
			}
			if _, err := toml.Decode(targetText, &target); err != nil || target.Package.Name == "" {
				limited = true
				continue
			}
			packageName, _ := spec["package"].(string)
			if packageName == "" {
				packageName = name
			}
			if packageName != target.Package.Name {
				limited = true
				continue
			}
			crate := name
			if name == packageName && target.Lib.Name != "" {
				crate = target.Lib.Name
			}
			names = append(names, strings.ReplaceAll(crate, "-", "_"))
		}
	}
	return names, limited, nil
}

func rustOptionalDependencyActive(name string, selected []string, definitions map[string][]string) bool {
	suppressed := false
	for _, values := range definitions {
		for _, value := range values {
			if value == "dep:"+name {
				suppressed = true
			}
		}
	}
	seen := map[string]bool{}
	queue := append([]string(nil), selected...)
	for len(queue) > 0 {
		feature := queue[0]
		queue = queue[1:]
		if seen[feature] {
			continue
		}
		seen[feature] = true
		if feature == "dep:"+name || (!suppressed && feature == name) || strings.HasPrefix(feature, name+"/") {
			return true
		}
		queue = append(queue, definitions[feature]...)
	}
	return false
}
