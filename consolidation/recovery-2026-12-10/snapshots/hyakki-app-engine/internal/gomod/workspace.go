package gomod

import "strings"

// ParseWorkspaceUses extracts use directives without validating the complete
// go.work syntax or deciding whether that workspace is active.
func ParseWorkspaceUses(source []byte) ([]string, bool) {
	var uses []string
	inBlock := false
	for _, line := range strings.Split(string(source), "\n") {
		tokens, ok := replacementTokens(line)
		if !ok {
			return nil, false
		}
		if len(tokens) == 0 {
			continue
		}
		if inBlock && len(tokens) == 1 && tokens[0] == ")" {
			inBlock = false
			continue
		}
		if !inBlock {
			if tokens[0] != "use" {
				continue
			}
			tokens = tokens[1:]
			if len(tokens) == 1 && tokens[0] == "(" {
				inBlock = true
				continue
			}
		}
		if len(tokens) != 1 || tokens[0] == "" || tokens[0] == "(" || tokens[0] == ")" {
			return nil, false
		}
		uses = append(uses, tokens[0])
	}
	return uses, !inBlock
}
