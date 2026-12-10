package query

import "testing"

func TestRustResolvedManifestEdition(t *testing.T) {
	source := func(file string) (string, bool, error) {
		if file == "Cargo.toml" {
			return "[workspace]\n[workspace.package]\nedition = \"2021\"\n", true, nil
		}
		return "", false, nil
	}
	for _, tc := range []struct{ manifest, want string }{
		{"[package]\nname = \"p\"\n", "2015"},
		{"[package]\nname = \"p\"\nedition = \"2018\"\n", "2018"},
		{"[package]\nname = \"p\"\nedition.workspace = true\n", "2021"},
	} {
		got, err := rustResolvedManifestEdition("member/Cargo.toml", tc.manifest, source)
		if err != nil || got != tc.want {
			t.Fatalf("got %q, want %q: %v", got, tc.want, err)
		}
	}
}
