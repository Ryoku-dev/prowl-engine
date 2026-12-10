package parse

import "testing"

func TestDetect(t *testing.T) {
	cases := []struct {
		path string
		head string
		want string
	}{
		{"foo.lua", "", "lua"},
		{"a/b/init.py", "", "python"},
		{"a/b/api.pyi", "", "python"},
		{"a/b/window.pyw", "", "python"},
		{"scripts/run.sh", "", "bash"},
		{"style.css", "", "css"},
		{"theme.scss", "", "scss"},
		{"waybar/config.json", "", "json"},
		{"alacritty.toml", "", "toml"},
		{"settings.yaml", "", "yaml"},
		{"bar.qml", "", "qml"},
		{"hypr/hyprland.conf", "", "hyprlang"},
		{"colors.rasi", "", "rasi"},
		{"sway/config", "", "generic"},
		{"i3/config", "", "generic"},
		{"picom.conf", "", "generic"},
		{"scripts/noext", "#!/usr/bin/env bash\n", "bash"},
		{"scripts/pyrun", "#!/usr/bin/python3\n", "python"},
		{"scripts/node", "#!/usr/bin/env node\n", "javascript"},
		{"scripts/shell", "#!/usr/bin/env -S sh -e\n", "bash"},
		{"scripts/python", "#!/usr/bin/env python3 -c bash\n", "python"},
		{"scripts/ruby", "#!/usr/bin/env ruby\n", "ruby"},
		{"scripts/php", "#!/usr/bin/php\n", "php"},
		{"scripts/unknown", "#!/usr/bin/env unknown-python\n", ""},
		{"widgets/bar.cpp", "", "cpp"},
		{"widgets/theme.hpp", "", "cpp"},
		{"widgets/template.tpp", "", "cpp"},
		{"widgets/template.ipp", "", "cpp"},
		{"widgets/template.inl", "", "cpp"},
		{"widgets/theme.h++", "", "cpp"},
		{"fish/config.fish", "", "fish"},
		{"scripts/frun", "#!/usr/bin/fish\n", "fish"},
		{"README.md", "", "markdown"},
		{"docs/install.mdx", "", "markdown"},
		{"shell/config.js", "", "javascript"},
		{"app.mjs", "", "javascript"},
		{"main.go", "", "go"},
		{"src/lib.rs", "", "rust"},
		{"src/app.ts", "", "typescript"},
		{"src/app.tsx", "", "tsx"},
		{"kernel/sched.c", "", "cpp"},
		{"include/sched.h", "", "cpp"},
		{"src/main/java/com/foo/Bar.java", "", "java"},
		{"app/models/user.rb", "", "ruby"},
		{"src/Service.cs", "", "csharp"},
		{"random", "", ""},
	}
	for _, c := range cases {
		if got := Detect(c.path, []byte(c.head)); got != c.want {
			t.Errorf("Detect(%q,%q)=%q want %q", c.path, c.head, got, c.want)
		}
	}
}
