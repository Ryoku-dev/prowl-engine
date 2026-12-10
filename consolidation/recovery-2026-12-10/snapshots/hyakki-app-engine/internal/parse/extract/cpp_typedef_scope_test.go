package extract

import "testing"

func TestCppLocalTypedefDoesNotInheritClassOwner(t *testing.T) {
	result := mustExtract(t, "cpp", "class Client { typedef int *Member; void save() { typedef int *Local; } };\n")
	owners := map[string]string{}
	for _, symbol := range result.Symbols {
		owners[symbol.Name] = symbol.Parent
	}
	if owner, ok := owners["Local"]; !ok || owner != "" {
		t.Errorf("local typedef owner = %q, present %v", owner, ok)
	}
	if owner, ok := owners["Member"]; !ok || owner != "Client" {
		t.Errorf("member typedef owner = %q, present %v", owner, ok)
	}
}
