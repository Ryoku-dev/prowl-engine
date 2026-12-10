package gomod

import "testing"

func TestParseRequires(t *testing.T) {
	got, ok := ParseRequires([]byte("module example.com/root\nrequire example.com/one v1.2.3\nrequire (\n \"example.com/two\" v0.0.0-20240101000000-abcdef123456 // indirect\n)\n"))
	if !ok || len(got) != 2 || got[0].Path != "example.com/one" || got[0].Version != "v1.2.3" || got[1].Path != "example.com/two" {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
	for _, version := range []string{"v0.0.0", "v1.2.3-0.20240101000000-abcdef123456", "v1.0.0-01a", "v1.2.3+incompatible", "v1.2.3+001"} {
		if _, ok := ParseRequires([]byte("require example.com/a " + version + "\n")); !ok {
			t.Errorf("rejected valid version %q", version)
		}
	}
	for _, text := range []string{"require (\nexample.com/a v1.0.0\n", "require example.com/a\n", "require example.com/a v1.0.0 extra\n", "require example.com/a nope\n", "require example.com/a v01.0.0\n", "require example.com/a v1.0.0-pre..x\n", "require example.com/a v1.0.0-01\n", "require example.com/a v1.0.0\nrequire example.com/a v1.1.0\n", "require \"unterminated\n"} {
		if _, ok := ParseRequires([]byte(text)); ok {
			t.Errorf("accepted %q", text)
		}
	}
}
