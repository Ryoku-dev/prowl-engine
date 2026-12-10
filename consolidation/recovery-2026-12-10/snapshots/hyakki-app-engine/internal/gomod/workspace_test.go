package gomod

import "testing"

func TestParseWorkspaceUses(t *testing.T) {
	uses, ok := ParseWorkspaceUses([]byte("go 1.23\nuse ./app // app\nuse (\n \"./space dir\"\n ../outside\n)\nreplace example.com/x => ./x\n"))
	if !ok || len(uses) != 3 || uses[0] != "./app" || uses[1] != "./space dir" || uses[2] != "../outside" {
		t.Fatalf("uses=%q ok=%v", uses, ok)
	}
	for _, text := range []string{"use (\n./app\n", "use ./app ./other\n", "use \"unterminated\n", "use )\n"} {
		if _, ok := ParseWorkspaceUses([]byte(text)); ok {
			t.Errorf("accepted %q", text)
		}
	}
}
