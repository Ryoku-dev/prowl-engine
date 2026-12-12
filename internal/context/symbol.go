package context

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
	"unicode"

	indexquery "github.com/neur0map/prowl/internal/query"
	"github.com/neur0map/prowl/internal/store"
)

func preciseNames(question string) []string {
	var names []string
	add := func(name string) {
		name = strings.Trim(name, "`\"'.,:;!?()[]{}")
		for i, r := range name {
			if !unicode.IsLetter(r) && r != '_' && (i == 0 || !unicode.IsDigit(r)) {
				return
			}
		}
		if name != "" {
			names = append(names, name)
		}
	}
	words := strings.Fields(question)
	if len(words) == 1 {
		add(words[0])
	}
	for i, quoted := range strings.Split(question, "`") {
		if i%2 == 1 {
			add(quoted)
		}
	}
	for _, word := range words {
		for i, r := range word {
			if r == '_' || i > 0 && unicode.IsUpper(r) {
				add(word)
				break
			}
		}
	}
	return uniqueStrings(names)
}

func symbolCandidates(target *store.Store, root, question string) ([]Candidate, error) {
	if target == nil || root == "" {
		return nil, nil
	}
	querier := indexquery.New(target)
	seen := map[int64]bool{}
	var out []Candidate
	for _, name := range preciseNames(question) {
		hits, err := target.SymbolsByName(name, 12)
		if err != nil {
			return nil, err
		}
		for _, hit := range hits {
			if seen[hit.ID] || hit.Name != name {
				continue
			}
			seen[hit.ID] = true
			definition, err := querier.Definition(root, strconv.FormatInt(hit.ID, 10))
			if err != nil {
				return nil, err
			}
			out = append(out, namedDefinitionCandidate(definition, queryTerms(question)))
			if len(out) == 12 {
				return out, nil
			}
		}
	}
	return out, nil
}

func namedDefinitionCandidate(definition indexquery.Definition, terms []string) Candidate {
	payload := definition.File + "\x00" + definition.Name + "\x00" + itoa(definition.LineStart)
	sum := sha256.Sum256([]byte(definition.Signature + "\x00" + definition.Code))
	id := "symbol:" + base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + hex.EncodeToString(sum[:])
	summary := definition.Signature
	if summary == "" {
		summary = firstParagraph([]byte(definition.Code))
	}
	candidate := Candidate{Item: Item{ID: id, Kind: "source", Title: definition.File + "#" + definition.Name, Summary: summary, WhySelected: []string{"exact named symbol"}, Freshness: "current", Confidence: 1, Audience: []string{"assistant", "user"}, Citations: []Citation{{URI: sourceResourceURI(definition.File), Path: definition.File, LineStart: definition.LineStart, LineEnd: definition.LineEnd}}, DetailResource: sourceResourceURI(definition.File)}, CompactContent: summary, StandardContent: definition.Code, FullContent: definition.Code, LexicalScore: lexicalScore(terms, definition.Code), DirectMatch: true, SymbolMatch: true}
	excerptHash := sha256.Sum256([]byte(definition.Code))
	candidate.Citations[0].ContentHash = hex.EncodeToString(excerptHash[:])
	if definition.Truncated {
		candidate.IncompleteStructure = true
		candidate.Citations[0].HashLineEnd = definition.LineStart + strings.Count(definition.Code, "\n")
		candidate.WhySelected = append(candidate.WhySelected, "upstream definition incomplete; recover the complete cited range")
	}
	return candidate
}

func (service *Service) symbolByID(id string) (Candidate, bool, error) {
	if service.Store == nil || !strings.HasPrefix(id, "symbol:") {
		return Candidate{}, false, nil
	}
	parts := strings.Split(strings.TrimPrefix(id, "symbol:"), ".")
	if len(parts) != 2 || len(parts[1]) != 64 {
		return Candidate{}, false, nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Candidate{}, false, nil
	}
	locator := strings.Split(string(payload), "\x00")
	if len(locator) != 3 {
		return Candidate{}, false, nil
	}
	hits, err := service.Store.SymbolsByName(locator[1], 100)
	if err != nil {
		return Candidate{}, false, err
	}
	querier := indexquery.New(service.Store)
	var found *Candidate
	for _, hit := range hits {
		if hit.File != locator[0] || hit.Name != locator[1] {
			continue
		}
		definition, err := querier.Definition(service.Root, strconv.FormatInt(hit.ID, 10))
		if err != nil {
			return Candidate{}, false, err
		}
		candidate := namedDefinitionCandidate(definition, nil)
		if candidate.ID != id {
			continue
		}
		if found != nil {
			return Candidate{}, false, errStaleSourceID
		}
		copy := candidate
		found = &copy
	}
	if found == nil {
		return Candidate{}, false, errStaleSourceID
	}
	return *found, true, nil
}
