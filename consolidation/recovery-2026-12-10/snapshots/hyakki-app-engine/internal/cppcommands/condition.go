package cppcommands

import (
	"context"
	"regexp"
	"strconv"
	"strings"
)

var simpleCondition = regexp.MustCompile(`^(?:defined(?:\s*\(\s*([A-Za-z_]\w*)\s*\)|\s+([A-Za-z_]\w*))|([A-Za-z_]\w*)|(0|1))$`)

// CompactConditionSource retains directive lines and line numbers for repeated
// condition checks without retaining complete indexed source files.
func CompactConditionSource(source []byte) []byte {
	var out strings.Builder
	block := false
	for _, line := range strings.Split(string(source), "\n") {
		var clean strings.Builder
		var quote byte
		unsafe := strings.HasSuffix(strings.TrimSpace(line), `\`) || strings.Contains(line, "??/") || strings.Contains(line, "??=") || strings.Contains(line, "%:")
		for i := 0; i < len(line); i++ {
			c := line[i]
			if block {
				if c == '*' && i+1 < len(line) && line[i+1] == '/' {
					block = false
					i++
				}
				clean.WriteByte(' ')
				continue
			}
			if quote != 0 {
				clean.WriteByte(c)
				if c == '\\' && i+1 < len(line) {
					i++
					clean.WriteByte(line[i])
					continue
				}
				if c == quote {
					quote = 0
				}
				continue
			}
			if c == 'R' && i+1 < len(line) && line[i+1] == '"' {
				unsafe = true
			}
			if c == '"' || c == '\'' {
				quote = c
				clean.WriteByte(c)
				continue
			}
			if c == '/' && i+1 < len(line) && line[i+1] == '*' {
				block = true
				i++
				clean.WriteByte(' ')
				continue
			}
			if c == '/' && i+1 < len(line) && line[i+1] == '/' {
				break
			}
			clean.WriteByte(c)
		}
		text := strings.TrimSpace(clean.String())
		if unsafe {
			out.WriteString("#prowl_unknown")
		} else if strings.HasPrefix(text, "#") || strings.Contains(text, "_Pragma") || strings.Contains(text, "__pragma") {
			out.WriteString(clean.String())
		}
		out.WriteByte('\n')
	}
	return []byte(out.String())
}

// ConditionAt evaluates simple, explicitly known compiler-macro predicates at
// a source line. Zero means unknown, -1 inactive, and 1 active. Any preceding
// include or macro mutation makes later macro-dependent conditions unknown.
func ConditionAt(source []byte, line int, cmd Search) int {
	values, _ := conditionLines(context.Background(), source, cmd)
	if line < 1 || line > len(values) {
		return 0
	}
	return int(values[line-1])
}

func conditionLines(ctx context.Context, source []byte, cmd Search) ([]int8, error) {
	if source == nil {
		return nil, nil
	}
	type frame struct {
		parent, taken, branch int
		sawElse               bool
	}
	var stack []frame
	active, macroSafe := 1, true
	negate := func(v int) int { return -v }
	and := func(a, b int) int {
		if a == -1 || b == -1 {
			return -1
		}
		if a == 1 && b == 1 {
			return 1
		}
		return 0
	}
	or := func(a, b int) int {
		if a == 1 || b == 1 {
			return 1
		}
		if a == -1 && b == -1 {
			return -1
		}
		return 0
	}
	eval := func(expr string) int {
		expr = strings.TrimSpace(expr)
		invert := false
		for strings.HasPrefix(expr, "!") {
			invert = !invert
			expr = strings.TrimSpace(expr[1:])
		}
		m := simpleCondition.FindStringSubmatch(expr)
		if m == nil {
			return 0
		}
		v := 0
		if m[4] != "" {
			if m[4] == "0" {
				v = -1
			} else {
				v = 1
			}
		} else if macroSafe && cmd.Valid && !cmd.MacroUnsafe {
			name := m[1]
			if name == "" {
				name = m[2]
			}
			if name == "" {
				name = m[3]
			}
			replacement, defined := cmd.Macros[name]
			if defined && (m[1] != "" || m[2] != "") {
				v = 1
			} else if defined {
				if x, err := strconv.ParseInt(strings.TrimSpace(replacement), 0, 64); err == nil {
					if x == 0 {
						v = -1
					} else {
						v = 1
					}
				}
			} else if cmd.Undefines[name] {
				v = -1
			}
		}
		if invert {
			v = negate(v)
		}
		return v
	}
	lines := strings.Split(string(source), "\n")
	result := make([]int8, len(lines))
	for i, raw := range lines {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		result[i] = int8(active)
		text := strings.TrimSpace(raw)
		if !strings.HasPrefix(text, "#") {
			if active != -1 && (strings.Contains(text, "_Pragma") || strings.Contains(text, "__pragma") || strings.Contains(text, "??=") || strings.HasSuffix(text, `\`)) {
				macroSafe = false
			}
			continue
		}
		text = strings.TrimSpace(text[1:])
		fields := strings.Fields(text)
		if len(fields) == 0 {
			continue
		}
		keyword := fields[0]
		operand := strings.TrimSpace(strings.TrimPrefix(text, keyword))
		switch keyword {
		case "prowl_unknown":
			return result, nil
		case "if", "ifdef", "ifndef":
			if keyword == "ifdef" {
				operand = "defined(" + operand + ")"
			}
			if keyword == "ifndef" {
				operand = "!defined(" + operand + ")"
			}
			value := eval(operand)
			stack = append(stack, frame{parent: active, taken: value, branch: value})
			active = and(active, value)
		case "elif":
			if len(stack) == 0 {
				return result, nil
			}
			f := &stack[len(stack)-1]
			if f.sawElse {
				return result, nil
			}
			value := eval(operand)
			f.branch = and(negate(f.taken), value)
			f.taken = or(f.taken, value)
			active = and(f.parent, f.branch)
		case "else":
			if len(stack) == 0 {
				return result, nil
			}
			f := &stack[len(stack)-1]
			if f.sawElse {
				return result, nil
			}
			f.sawElse = true
			f.branch = negate(f.taken)
			active = and(f.parent, f.branch)
		case "endif":
			if len(stack) == 0 {
				return result, nil
			}
			active = stack[len(stack)-1].parent
			stack = stack[:len(stack)-1]
		case "define", "undef", "include", "include_next", "import":
			if active != -1 {
				macroSafe = false
			}
		}
	}
	return result, nil
}
