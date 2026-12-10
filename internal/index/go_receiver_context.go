package index

import (
	"bytes"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
)

// goReceiverConstraint captures the build condition as a Go build expression.
// A question mark means the header could not be interpreted safely.
func goReceiverConstraint(rel string, data []byte) string {
	var current, legacy constraint.Expr
	end := 0
	p := data
	ended, inBlock := false, false
	for len(p) > 0 {
		line := p
		if i := bytes.IndexByte(line, '\n'); i >= 0 {
			line, p = line[:i], p[i+1:]
		} else {
			p = nil
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 && !ended {
			end = len(data) - len(p)
			continue
		}
		if !bytes.HasPrefix(line, []byte("//")) {
			ended = true
		}
		if !inBlock && constraint.IsGoBuild(string(line)) {
			if current != nil {
				return "?"
			}
			x, err := constraint.Parse(string(line))
			if err != nil {
				return "?"
			}
			current = x
		}
		for len(line) > 0 {
			if inBlock {
				i := bytes.Index(line, []byte("*/"))
				if i < 0 {
					line = nil
					break
				}
				inBlock = false
				line = bytes.TrimSpace(line[i+2:])
				continue
			}
			if bytes.HasPrefix(line, []byte("//")) {
				line = nil
				break
			}
			if bytes.HasPrefix(line, []byte("/*")) {
				inBlock = true
				line = bytes.TrimSpace(line[2:])
				continue
			}
			p = nil
			break
		}
	}
	if current == nil {
		for _, line := range bytes.Split(data[:end], []byte("\n")) {
			text := string(bytes.TrimSpace(line))
			if !constraint.IsPlusBuild(text) {
				continue
			}
			x, err := constraint.Parse(text)
			if err != nil {
				return "?"
			}
			if legacy == nil {
				legacy = x
			} else {
				legacy = &constraint.AndExpr{X: legacy, Y: x}
			}
		}
		current = legacy
	}
	base, _, _ := strings.Cut(filepath.Base(rel), ".")
	if i := strings.Index(base, "_"); i >= 0 {
		parts := strings.Split(base[i:], "_")
		if len(parts) > 0 && parts[len(parts)-1] == "test" {
			parts = parts[:len(parts)-1]
		}
		osNames := " aix android darwin dragonfly freebsd hurd illumos ios js linux nacl netbsd openbsd plan9 solaris wasip1 windows zos "
		archNames := " 386 amd64 amd64p32 arm arm64 arm64be armbe loong64 mips mipsle mips64 mips64le mips64p32 mips64p32le ppc ppc64 ppc64le riscv riscv64 s390 s390x sparc sparc64 wasm "
		known := func(list, s string) bool { return s != "" && strings.Contains(list, " "+s+" ") }
		n := len(parts)
		var tags []string
		if n >= 2 && known(osNames, parts[n-2]) && known(archNames, parts[n-1]) {
			tags = parts[n-2:]
		} else if n >= 1 && (known(osNames, parts[n-1]) || known(archNames, parts[n-1])) {
			tags = parts[n-1:]
		}
		for _, tag := range tags {
			x := &constraint.TagExpr{Tag: tag}
			if current == nil {
				current = x
			} else {
				current = &constraint.AndExpr{X: current, Y: x}
			}
		}
	}
	file, err := parser.ParseFile(token.NewFileSet(), rel, data, parser.ImportsOnly)
	if err != nil {
		return "?"
	}
	cgo := false
	for _, imp := range file.Imports {
		name, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return "?"
		}
		if name == "C" {
			cgo = true
		}
	}
	result := ""
	if current != nil {
		result = current.String()
	}
	if cgo {
		result += ";cgo"
	}
	return result
}
