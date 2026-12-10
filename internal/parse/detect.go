// Package parse loads Tree-sitter grammars and detects file languages.
package parse

import (
	"bytes"
	"path/filepath"
	"strings"
)

// Detect returns the canonical language id for a file, or "" if unsupported.
// relPath is relative to the project root; head is the first bytes of the file
// (for shebang sniffing) and may be empty.
//
// Language ids: lua, python, javascript, bash, css, scss, json, yaml, toml,
// ini, qml, markdown, hyprlang (real grammars); rasi, generic (handled by the
// line-oriented generic extractor).
func Detect(relPath string, head []byte) string {
	base := filepath.Base(relPath)
	ext := strings.ToLower(filepath.Ext(base))
	lower := strings.ToLower(relPath)

	// Bespoke WM config family by path marker (often generic basenames).
	switch {
	case strings.Contains(lower, "hypr/") && (ext == ".conf" || base == "hyprland.conf"):
		return "hyprlang"
	case ext == ".rasi":
		return "rasi"
	}

	switch ext {
	case ".lua":
		return "lua"
	case ".py", ".pyi", ".pyw":
		return "python"
	case ".js", ".mjs", ".cjs", ".jsx":
		return "javascript"
	case ".ts", ".mts", ".cts":
		return "typescript"
	case ".tsx":
		return "tsx"
	case ".md", ".mdx", ".markdown":
		return "markdown"
	case ".sh", ".bash", ".zsh":
		return "bash"
	case ".css":
		return "css"
	case ".scss":
		return "scss"
	case ".json", ".jsonc":
		return "json"
	case ".yaml", ".yml":
		return "yaml"
	case ".toml":
		return "toml"
	case ".ini":
		return "ini"
	case ".qml":
		return "qml"
	case ".cpp", ".cc", ".cxx", ".c++", ".hpp", ".hh", ".hxx", ".h++", ".ipp", ".tpp", ".inl", ".c", ".h":
		return "cpp"
	case ".fish":
		return "fish"
	case ".go":
		return "go"
	case ".rs":
		return "rust"
	case ".java":
		return "java"
	case ".rb":
		return "ruby"
	case ".cs":
		return "csharp"
	case ".php", ".phtml":
		return "php"
	case ".kt", ".kts":
		return "kotlin"
	case ".dart":
		return "dart"
	case ".ex", ".exs":
		return "elixir"
	case ".swift":
		return "swift"
	case ".plist", ".entitlements":
		return "plist"
	case ".pbxproj":
		return "pbxproj"
	case ".xcconfig":
		return "xcconfig"
	case ".conf":
		return "generic"
	}

	if sb := shebangLang(head); sb != "" {
		return sb
	}

	// Extensionless WM configs (sway/i3 use a file literally named "config").
	if base == "config" && (strings.Contains(lower, "sway/") || strings.Contains(lower, "i3/")) {
		return "generic"
	}
	return ""
}

func shebangLang(head []byte) string {
	if !bytes.HasPrefix(head, []byte("#!")) {
		return ""
	}
	line := head
	if i := bytes.IndexByte(head, '\n'); i >= 0 {
		line = head[:i]
	}
	args := strings.Fields(string(line[2:]))
	if len(args) == 0 {
		return ""
	}
	interpreter := filepath.Base(args[0])
	if interpreter == "env" {
		args = args[1:]
		for len(args) > 0 {
			switch {
			case args[0] == "-S" || args[0] == "--split-string" || args[0] == "-i" || args[0] == "--ignore-environment":
				args = args[1:]
			case args[0] == "-u" || args[0] == "--unset":
				if len(args) < 2 {
					return ""
				}
				args = args[2:]
			case args[0] == "--":
				args = args[1:]
				goto command
			case strings.HasPrefix(args[0], "-"):
				return ""
			case strings.Contains(args[0], "="):
				args = args[1:]
			default:
				goto command
			}
		}
	command:
		if len(args) == 0 {
			return ""
		}
		interpreter = filepath.Base(args[0])
	}
	switch interpreter {
	case "sh", "bash", "zsh":
		return "bash"
	case "lua", "luajit":
		return "lua"
	case "fish":
		return "fish"
	case "node", "nodejs":
		return "javascript"
	case "ruby":
		return "ruby"
	case "php":
		return "php"
	}
	if suffix, ok := strings.CutPrefix(interpreter, "python"); ok {
		for _, c := range suffix {
			if (c < '0' || c > '9') && c != '.' {
				return ""
			}
		}
		return "python"
	}
	return ""
}
