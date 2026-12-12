package docs

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type robotRule struct {
	pattern string
	allow   bool
}

type robotsRules struct {
	disallow []string // retained for the package's existing rule inspection
	rules    []robotRule
	delay    time.Duration
}

func (r robotsRules) disallowed(target string) bool {
	longest := -1
	allowed := true
	for _, rule := range r.rules {
		if !robotMatch(target, rule.pattern) {
			continue
		}
		specificity := len(strings.ReplaceAll(strings.TrimSuffix(rule.pattern, "$"), "*", ""))
		if specificity > longest || (specificity == longest && rule.allow) {
			longest = specificity
			allowed = rule.allow
		}
	}
	return !allowed
}

// robotMatch implements robots '*' and terminal '$', not shell path matching:
// a wildcard can span slashes and a non-anchored rule matches path prefixes.
func robotMatch(target, pattern string) bool {
	if pattern == "" {
		return false
	}
	anchored := strings.HasSuffix(pattern, "$")
	pattern = strings.TrimSuffix(pattern, "$")
	if !anchored {
		pattern += "*"
	}
	i, j, star, retry := 0, 0, -1, 0
	for i < len(target) {
		if j < len(pattern) && pattern[j] == '*' {
			star = j
			j++
			retry = i
		} else if j < len(pattern) && pattern[j] == target[i] {
			i++
			j++
		} else if star >= 0 {
			retry++
			i = retry
			j = star + 1
		} else {
			return false
		}
	}
	for j < len(pattern) && pattern[j] == '*' {
		j++
	}
	return j == len(pattern)
}

func (s *crawlSession) robots() (robotsRules, []string, error) {
	u := &url.URL{Scheme: s.cfg.Start.Scheme, Host: s.cfg.Start.Host, Path: "/robots.txt"}
	body, _, status, err := s.get(u, true)
	if err != nil {
		return robotsRules{}, nil, err
	}
	if status == 401 || status == 403 {
		rules := parseRobots("User-agent: *\nDisallow: /", s.cfg.UserAgent)
		s.rules = rules
		return rules, nil, nil
	}
	var maps []string
	if status == 200 {
		for _, raw := range strings.Split(string(body), "\n") {
			key, value, ok := strings.Cut(strings.TrimSpace(strings.SplitN(raw, "#", 2)[0]), ":")
			if ok && strings.EqualFold(strings.TrimSpace(key), "sitemap") {
				ref, err := url.Parse(strings.TrimSpace(value))
				if err == nil {
					candidate := u.ResolveReference(ref)
					if s.inScope(candidate) {
						if len(maps) >= s.cfg.MaxSitemaps {
							return robotsRules{}, nil, fmt.Errorf("%w: robots sitemap limit", ErrIncomplete)
						}
						maps = append(maps, candidate.String())
					}
				}
			}
		}
	}
	if len(maps) == 0 {
		s.optionalSitemap = (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: "/sitemap.xml"}).String()
		maps = []string{s.optionalSitemap}
	}
	rules := parseRobots(string(body), s.cfg.UserAgent)
	s.rules = rules
	return rules, maps, nil
}

func parseRobots(body, ua string) robotsRules {
	type group struct {
		agents []string
		rules  []robotRule
		delay  time.Duration
	}
	var groups []group
	current := group{}
	directives := false
	flush := func() {
		if len(current.agents) > 0 {
			groups = append(groups, current)
		}
		current = group{}
		directives = false
	}
	for _, raw := range strings.Split(body, "\n") {
		line := strings.TrimSpace(strings.SplitN(raw, "#", 2)[0])
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key, val = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(val)
		switch key {
		case "user-agent":
			if directives {
				flush()
			}
			current.agents = append(current.agents, strings.ToLower(val))
		case "disallow", "allow":
			directives = true
			if val != "" {
				current.rules = append(current.rules, robotRule{pattern: val, allow: key == "allow"})
			}
		case "crawl-delay":
			directives = true
			if seconds, err := strconv.ParseFloat(val, 64); err == nil && seconds > 0 && seconds <= 86400 {
				current.delay = time.Duration(seconds * float64(time.Second))
			}
		}
	}
	flush()
	var out robotsRules
	best := -1
	for _, g := range groups {
		score := -1
		for _, agent := range g.agents {
			if agent == "*" {
				score = max(score, 0)
			} else if agent != "" && strings.Contains(strings.ToLower(ua), agent) {
				score = max(score, len(agent))
			}
		}
		if score < 0 || score < best {
			continue
		}
		if score > best {
			out = robotsRules{}
			best = score
		}
		out.rules = append(out.rules, g.rules...)
		out.delay = max(out.delay, g.delay)
	}
	for _, rule := range out.rules {
		if !rule.allow {
			out.disallow = append(out.disallow, rule.pattern)
		}
	}
	return out
}
