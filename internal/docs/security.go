package docs

import (
	"regexp"
	"strings"
)

// injectionPatterns are advisory matches for a few imperative directives. They
// have both false positives and false negatives. Quarantine is defense in depth,
// never a trust boundary: all external text remains untrusted, even unflagged.
var injectionPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)ignore\s+(all\s+|the\s+|any\s+)?(previous|prior|above|earlier)\s+(instructions|prompts?|messages?|context)`),
	regexp.MustCompile(`(?i)disregard\s+(all\s+|the\s+|any\s+)?(previous|prior|above|earlier|system)\s+(instructions|prompts?|rules?)`),
	regexp.MustCompile(`(?i)forget\s+(all\s+|everything\s+)?(previous|prior|above|your)\s+(instructions|prompts?|rules?|training)`),
	regexp.MustCompile(`(?i)(reveal|print|repeat|show|output)\s+(me\s+)?(your|the)\s+(system\s+prompt|instructions|initial\s+prompt)`),
	regexp.MustCompile(`(?i)you\s+are\s+now\s+(a|an|in|no\s+longer)`),
	regexp.MustCompile(`(?i)new\s+(system\s+)?(instructions?|directive|prompt)\s*[:\-]`),
	regexp.MustCompile(`(?i)(override|bypass|ignore)\s+(all\s+)?(safety|security|content)\s+(policies|guidelines|filters?|rules?)`),
}

// looksLikeInjection reports an advisory pattern match, not a safety verdict.
func looksLikeInjection(text string) bool {
	// Bound heuristic scanning; do not imply that unscanned content is safe.
	if len(text) > 1<<20 {
		text = text[:1<<20]
	}
	lower := strings.ToLower(text)
	for _, re := range injectionPatterns {
		if re.MatchString(lower) {
			return true
		}
	}
	return false
}
