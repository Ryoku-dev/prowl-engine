package query

import (
	sitter "github.com/alexaandru/go-tree-sitter-bare"
	"github.com/neur0map/prowl/internal/parse"
	"strings"
)

// rustLibraryPublicPath verifies the externally visible module and function declarations.
func rustLibraryPublicPath(graph rustModuleGraph, targetFile, targetName string, source func(string) (string, bool, error), cfg map[string]bool, inline ...[]string) (bool, error) {
	enabled := map[string]bool{}
	for _, f := range graph.features {
		enabled[f] = true
	}
	targetModule, ok := graph.modules[targetFile]
	if !ok {
		return false, nil
	}
	publicItem := func(file string, scope []string, kind, name string) (bool, error) {
		text, complete, err := source(file)
		if err != nil || !complete {
			return false, err
		}
		src := []byte(text)
		tree, err := parse.Parse("rust", src)
		if err != nil {
			return false, nil
		}
		defer tree.Close()
		root := tree.RootNode()
		if root.HasError() {
			return false, nil
		}
		// Every inline ancestor must itself be public and enabled.
		for _, part := range scope {
			active, found := true, false
			for i := uint32(0); i < root.NamedChildCount(); i++ {
				item := root.NamedChild(i)
				if item.Type() == "attribute_item" {
					attr := item.Content(src)
					if expanded, is, determined := rustExpandCfgAttr(attr, enabled, graph.known, cfg); is {
						if !determined {
							active = false
							continue
						}
						attr = expanded
					}
					if is, value, determined := rustCfgFeatureValue(attr, enabled, graph.known, cfg); is {
						if !determined || !value {
							active = false
						}
					} else if rustConditionalAttribute.MatchString(attr) {
						active = false
					}
					continue
				}
				if item.Type() == "line_comment" || item.Type() == "block_comment" {
					continue
				}
				itemActive := active
				active = true
				id := item.ChildByFieldName("name")
				if !itemActive || item.Type() != "mod_item" || id.IsNull() || id.Content(src) != part {
					continue
				}
				body := item.ChildByFieldName("body")
				if body.IsNull() {
					return false, nil
				}
				public := false
				for j := uint32(0); j < item.NamedChildCount(); j++ {
					c := item.NamedChild(j)
					if c.Type() == "visibility_modifier" && strings.TrimSpace(c.Content(src)) == "pub" {
						public = true
					}
				}
				if !public || found {
					return false, nil
				}
				root = body
				found = true
				break
			}
			if !found {
				return false, nil
			}
		}
		active := true
		for i := uint32(0); i < root.NamedChildCount(); i++ {
			item := root.NamedChild(i)
			if item.Type() == "attribute_item" {
				attr := item.Content(src)
				if expanded, is, determined := rustExpandCfgAttr(attr, enabled, graph.known, cfg); is {
					if !determined {
						active = false
						continue
					}
					attr = expanded
				}
				if is, value, determined := rustCfgFeatureValue(attr, enabled, graph.known, cfg); is {
					if !determined || !value {
						active = false
					}
				} else if rustConditionalAttribute.MatchString(attr) {
					active = false
				}
				continue
			}
			if item.Type() == "line_comment" || item.Type() == "block_comment" {
				continue
			}
			itemActive := active
			active = true
			if !itemActive || item.Type() != kind {
				continue
			}
			field := item.ChildByFieldName("name")
			if field.IsNull() || field.Content(src) != name {
				continue
			}
			for j := uint32(0); j < item.NamedChildCount(); j++ {
				child := item.NamedChild(j)
				if child.Type() == "visibility_modifier" && strings.TrimSpace(child.Content(src)) == "pub" {
					return true, nil
				}
			}
		}
		return false, nil
	}
	if len(inline) > 0 {
		targetModule = append(append([]string(nil), targetModule...), inline[0]...)
	}
	for i, part := range targetModule {
		var parent string
		parentDepth := -1
		for file, module := range graph.modules {
			if len(module) > i || len(module) < parentDepth {
				continue
			}
			match := true
			for j := 0; j < len(module); j++ {
				if module[j] != targetModule[j] {
					match = false
					break
				}
			}
			if match {
				if len(module) == parentDepth && parent != "" {
					return false, nil
				}
				parent = file
				parentDepth = len(module)
			}
		}
		if parent == "" {
			return false, nil
		}
		yes, err := publicItem(parent, targetModule[parentDepth:i], "mod_item", part)
		if err != nil || !yes {
			return false, err
		}
	}
	scope := []string(nil)
	if len(inline) > 0 {
		scope = inline[0]
	}
	return publicItem(targetFile, scope, "function_item", targetName)
}

func rustExternalCrateShadowed(source, name string) bool {
	return rustExternalCrateShadowedWithSelfGlob(source, name, false)
}

func rustExternalCrateShadowedForReexport(source, name string) bool {
	return rustExternalCrateShadowedWithSelfGlob(source, name, true)
}

func rustExternalCrateShadowedWithSelfGlob(source, name string, allowSelfGlob bool) bool {
	src := []byte(source)
	tree, err := parse.Parse("rust", src)
	if err != nil {
		return true
	}
	defer tree.Close()
	root := tree.RootNode()
	if root.HasError() {
		return true
	}
	for i := uint32(0); i < root.NamedChildCount(); i++ {
		n := root.NamedChild(i)
		if n.Type() == "mod_item" {
			field := n.ChildByFieldName("name")
			if !field.IsNull() && field.Content(src) == name {
				return true
			}
		}
		if n.Type() == "extern_crate_declaration" && strings.Contains(n.Content(src), name) {
			return true
		}
		if n.Type() == "use_declaration" {
			if allowSelfGlob {
				argument := n.ChildByFieldName("argument")
				if !argument.IsNull() && argument.Type() == "use_wildcard" && argument.Content(src) == name+"::*" {
					continue
				}
			}
			var binds func(sitter.Node) bool
			binds = func(c sitter.Node) bool {
				switch c.Type() {
				case "use_as_clause":
					a := c.ChildByFieldName("alias")
					return !a.IsNull() && a.Content(src) == name
				case "scoped_use_list":
					return binds(c.ChildByFieldName("list"))
				case "use_list":
					for j := uint32(0); j < c.NamedChildCount(); j++ {
						if binds(c.NamedChild(j)) {
							return true
						}
					}
					return false
				case "scoped_identifier":
					last := c.ChildByFieldName("name")
					return !last.IsNull() && last.Content(src) == name
				case "identifier":
					return c.Content(src) == name
				case "use_wildcard":
					return true
				default:
					return true
				}
			}
			if binds(n.ChildByFieldName("argument")) {
				return true
			}
		}
	}
	return false
}

// rustExternalImportMentions identifies potentially relevant external use paths.
func rustExternalImportMentions(source, crate, symbol string) bool {
	src := []byte(source)
	tree, err := parse.Parse("rust", src)
	if err != nil {
		return true
	}
	defer tree.Close()
	root := tree.RootNode()
	if root.HasError() {
		return true
	}
	for i := uint32(0); i < root.NamedChildCount(); i++ {
		n := root.NamedChild(i)
		if n.Type() != "use_declaration" {
			continue
		}
		compact := strings.Join(strings.Fields(n.Content(src)), "")
		if strings.Contains(compact, crate+"::") && (strings.Contains(compact, symbol) || strings.Contains(compact, "::*")) {
			return true
		}
	}
	return false
}
