package query

import (
	"strconv"
	"strings"
)

type rustCfgParser struct {
	text     string
	pos      int
	features map[string]bool
	known    bool
	cfg      map[string]bool
}

// -1 means unknown; 0 and 1 mean false and true.
func (p *rustCfgParser) expr() (int, bool) {
	p.space()
	start := p.pos
	for p.pos < len(p.text) && ((p.text[p.pos] >= 'a' && p.text[p.pos] <= 'z') || (p.text[p.pos] >= 'A' && p.text[p.pos] <= 'Z') || (p.text[p.pos] >= '0' && p.text[p.pos] <= '9') || p.text[p.pos] == '_') {
		p.pos++
	}
	if start == p.pos {
		return -1, false
	}
	name := p.text[start:p.pos]
	p.space()
	if p.take('=') {
		p.space()
		if p.pos >= len(p.text) || p.text[p.pos] != '"' {
			return -1, false
		}
		start = p.pos
		p.pos++
		for p.pos < len(p.text) && p.text[p.pos] != '"' {
			if p.text[p.pos] == '\\' {
				p.pos++
			}
			p.pos++
		}
		if p.pos >= len(p.text) {
			return -1, false
		}
		p.pos++
		value, err := strconv.Unquote(p.text[start:p.pos])
		if err != nil {
			return -1, false
		}
		if name != "feature" {
			if p.cfg == nil {
				return -1, true
			}
			if p.cfg[name+"="+strconv.Quote(value)] {
				return 1, true
			}
			return 0, true
		}
		if !p.known {
			return -1, true
		}
		if p.features[value] {
			return 1, true
		}
		return 0, true
	}
	if !p.take('(') {
		if p.cfg == nil {
			return -1, true
		}
		if p.cfg[name] {
			return 1, true
		}
		return 0, true
	}
	var values []int
	for {
		p.space()
		if p.take(')') {
			break
		}
		value, ok := p.expr()
		if !ok {
			return -1, false
		}
		values = append(values, value)
		p.space()
		if p.take(')') {
			break
		}
		if !p.take(',') {
			return -1, false
		}
	}
	switch name {
	case "all":
		result := 1
		for _, value := range values {
			if value == 0 {
				return 0, true
			}
			if value < 0 {
				result = -1
			}
		}
		return result, true
	case "any":
		result := 0
		for _, value := range values {
			if value == 1 {
				return 1, true
			}
			if value < 0 {
				result = -1
			}
		}
		return result, true
	case "not":
		if len(values) != 1 {
			return -1, false
		}
		if values[0] < 0 {
			return -1, true
		}
		return 1 - values[0], true
	default:
		return -1, true
	}
}

func (p *rustCfgParser) space() {
	for p.pos < len(p.text) && (p.text[p.pos] == ' ' || p.text[p.pos] == '\n' || p.text[p.pos] == '\t' || p.text[p.pos] == '\r') {
		p.pos++
	}
}
func (p *rustCfgParser) take(c byte) bool {
	if p.pos < len(p.text) && p.text[p.pos] == c {
		p.pos++
		return true
	}
	return false
}

func rustCfgFeatureValue(attribute string, features map[string]bool, known bool, cfgs ...map[string]bool) (bool, bool, bool) {
	attribute = strings.TrimSpace(attribute)
	if !strings.HasPrefix(attribute, "#") || !strings.HasSuffix(attribute, "]") {
		return false, false, false
	}
	inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(attribute, "#"), "]"))
	inner = strings.TrimSpace(strings.TrimPrefix(inner, "!"))
	if !strings.HasPrefix(inner, "[") {
		return false, false, false
	}
	inner = strings.TrimSpace(inner[1:])
	if !strings.HasPrefix(inner, "cfg") {
		return false, false, false
	}
	return rustCfgOuterValue(inner, features, known, cfgs...)
}

func rustCfgOuterValue(inner string, features map[string]bool, known bool, cfgs ...map[string]bool) (bool, bool, bool) {
	if !strings.HasPrefix(inner, "cfg") {
		return false, false, false
	}
	p := rustCfgParser{text: inner[3:], features: features, known: known, cfg: optionalRustCfg(cfgs)}
	p.space()
	if !p.take('(') {
		return false, false, false
	}
	value, ok := p.expr()
	p.space()
	if !ok || !p.take(')') {
		return true, false, false
	}
	p.space()
	if p.pos != len(p.text) {
		return true, false, false
	}
	return true, value == 1, value >= 0
}

func rustExpandCfgAttr(attribute string, features map[string]bool, known bool, cfgs ...map[string]bool) (string, bool, bool) {
	attrs, recognized, determined := rustExpandCfgAttrs(attribute, features, known, cfgs...)
	if !determined {
		return "", recognized, false
	}
	var pathAttr string
	unknown, inactive := false, false
	for _, attr := range attrs {
		if isCfg, active, resolved := rustCfgFeatureValue(attr, features, known, cfgs...); isCfg {
			if !resolved {
				unknown = true
			} else if !active {
				inactive = true
			}
		} else if rustPathAttribute.MatchString(attr) {
			if pathAttr != "" {
				return "", recognized, false
			}
			pathAttr = attr
		} else {
			return "", recognized, false
		}
	}
	if inactive {
		return "#[cfg(any())]", recognized, true
	}
	if unknown {
		return "", recognized, false
	}
	return pathAttr, recognized, true
}

func rustExpandCfgAttrs(attribute string, features map[string]bool, known bool, cfgs ...map[string]bool) ([]string, bool, bool) {
	return rustExpandCfgAttrsDepth(attribute, features, known, 0, cfgs...)
}

func rustExpandCfgAttrsDepth(attribute string, features map[string]bool, known bool, depth int, cfgs ...map[string]bool) ([]string, bool, bool) {
	if depth > 32 {
		return nil, true, false
	}
	attribute = strings.TrimSpace(attribute)
	if !strings.HasPrefix(attribute, "#") || !strings.HasSuffix(attribute, "]") {
		return nil, false, false
	}
	inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(attribute, "#"), "]"))
	inner = strings.TrimSpace(strings.TrimPrefix(inner, "!"))
	if !strings.HasPrefix(inner, "[") {
		return nil, false, false
	}
	inner = strings.TrimSpace(inner[1:])
	if !strings.HasPrefix(inner, "cfg_attr") {
		return nil, false, false
	}
	p := rustCfgParser{text: inner[len("cfg_attr"):], features: features, known: known, cfg: optionalRustCfg(cfgs)}
	p.space()
	if !p.take('(') {
		return nil, false, false
	}
	value, ok := p.expr()
	p.space()
	if !ok || !p.take(',') {
		return nil, true, false
	}
	rest := strings.TrimSpace(p.text[p.pos:])
	if !strings.HasSuffix(rest, ")") {
		return nil, true, false
	}
	rest = strings.TrimSpace(strings.TrimSuffix(rest, ")"))
	if value == 0 {
		return nil, true, true
	}
	if value < 0 {
		return nil, true, false
	}
	if strings.Contains(rest, `r#`) {
		return nil, true, false
	}
	var parts []string
	start, nesting := 0, 0
	quoted, escaped := false, false
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if quoted {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				quoted = false
			}
			continue
		}
		switch c {
		case '"':
			quoted = true
		case '(':
			nesting++
		case ')':
			nesting--
			if nesting < 0 {
				return nil, true, false
			}
		case ',':
			if nesting == 0 {
				parts = append(parts, strings.TrimSpace(rest[start:i]))
				start = i + 1
			}
		}
	}
	if quoted || nesting != 0 {
		return nil, true, false
	}
	parts = append(parts, strings.TrimSpace(rest[start:]))
	var result []string
	for _, part := range parts {
		if part == "" {
			continue
		}
		expanded := "#[" + part + "]"
		if nested, isNested, determined := rustExpandCfgAttrsDepth(expanded, features, known, depth+1, cfgs...); isNested {
			if !determined {
				return nil, true, false
			}
			result = append(result, nested...)
		} else if rustPathAttribute.MatchString(expanded) {
			result = append(result, expanded)
		} else if recognized, _, _ := rustCfgFeatureValue(expanded, features, known, cfgs...); recognized {
			result = append(result, expanded)
		} else {
			return nil, true, false
		}
	}
	return result, true, true
}

func optionalRustCfg(cfgs []map[string]bool) map[string]bool {
	if len(cfgs) == 0 {
		return nil
	}
	return cfgs[0]
}
