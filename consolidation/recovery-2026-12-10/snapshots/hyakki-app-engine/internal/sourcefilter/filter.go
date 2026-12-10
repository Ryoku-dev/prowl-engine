package sourcefilter

import (
	"bytes"
	"path/filepath"
	"strings"
)

func Canonical(rel string, data []byte) []byte {
	if isInstalledSkillPath(rel) {
		return nil
	}
	if !strings.EqualFold(filepath.Base(rel), "AGENTS.md") {
		return data
	}
	out := bytes.Clone(data)
	markers := [][2]string{{"<!-- prowl-agent -->", "<!-- /prowl-agent -->"}, {"<!-- prowl-agent:map -->", "<!-- /prowl-agent:map -->"}}
	for _, m := range markers {
		from := 0
		for {
			i := bytes.Index(out[from:], []byte(m[0]))
			if i < 0 {
				break
			}
			start := from + i
			j := bytes.Index(out[start:], []byte(m[1]))
			if j < 0 {
				break
			}
			end := start + j + len(m[1])
			for k := start; k < end; k++ {
				if out[k] != '\n' && out[k] != '\r' {
					out[k] = ' '
				}
			}
			from = end
		}
	}
	return out
}

func isInstalledSkillPath(rel string) bool {
	if !strings.EqualFold(filepath.Base(rel), "SKILL.md") {
		return false
	}
	segments := strings.Split(filepath.ToSlash(rel), "/")
	for i := 1; i < len(segments); i++ {
		if segments[i] == "skills" && strings.HasPrefix(segments[i-1], ".") {
			return true
		}
	}
	return false
}
