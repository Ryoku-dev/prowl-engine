package context

import (
	"context"
	"path/filepath"
	"sort"
	"strings"

	"github.com/neur0map/prowl/internal/store"
	"github.com/neur0map/prowl/internal/traverse"
)

func graphCandidates(target *store.Store, direct []Candidate, limit int) ([]Candidate, error) {
	if target == nil || len(direct) == 0 || limit <= 0 {
		return nil, nil
	}
	directPaths := map[string]bool{}
	for _, candidate := range direct {
		if len(candidate.Citations) > 0 {
			directPaths[candidate.Citations[0].Path] = true
		}
	}
	type neighbor struct {
		relation store.Relationship
		line     int
	}
	related := map[string]neighbor{}
	visited := map[string]bool{}
	kinds := []string{"includes", "includes_system", "includes_relative", "includes_compiler_macro", "includes_compiler_macro_direct", "cpp_forced", "references", "execs", "binds", "autostarts", "instantiates", "uses", "pkg", "calls"}
	for _, candidate := range direct {
		if len(related) >= limit || len(visited) >= 8 {
			break
		}
		if len(candidate.Citations) == 0 {
			continue
		}
		path := candidate.Citations[0].Path
		if path == "" || visited[path] {
			continue
		}
		visited[path] = true
		relations, _, err := target.GraphRelationships(context.Background(), path, "both", kinds, 64)
		if err != nil {
			return nil, err
		}
		for _, relation := range relations {
			if !relation.Resolved {
				continue
			}
			other, line := relation.Target, relation.TargetLine
			if relation.Source != path {
				other, line = relation.Source, relation.Line
			}
			if other == "" || directPaths[other] {
				continue
			}
			previous, exists := related[other]
			if !exists || previous.line == 0 && line > 0 {
				related[other] = neighbor{relation, line}
			}
			if len(related) == limit {
				break
			}
		}
	}
	paths := make([]string, 0, len(related))
	for path := range related {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	out := make([]Candidate, 0, len(paths))
	for _, path := range paths {
		match := related[path]
		var chunk store.ChunkBody
		var found bool
		var err error
		if match.line > 0 {
			chunk, found, err = target.ChunkContaining(path, match.line)
		} else {
			chunk, found, err = target.FirstChunk(path)
		}
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		excerpt := focusedExcerpt(chunk.Text, chunk.StartLine, match.line)
		proof := traverse.Annotate(match.relation)
		reasons := []string{"graph distance 1 via " + proof.Kind, proof.Provenance}
		if match.line == 0 {
			reasons = append(reasons, "file-level target; excerpt is orientation, not a target declaration")
		}
		citations := []Citation{{URI: sourceResourceURI(path), Path: filepath.ToSlash(path), LineStart: chunk.StartLine, LineEnd: citationEndLine(chunk.StartLine, chunk.Text)}}
		if proof.Line > 0 {
			citations = append(citations, Citation{URI: sourceResourceURI(proof.Source), Path: proof.Source, LineStart: proof.Line, LineEnd: proof.Line})
		}
		out = append(out, Candidate{Item: Item{ID: sourceID(chunk.File, chunk.StartLine, chunk.Text), Kind: "source", Title: filepath.ToSlash(path), Summary: compactSynopsis(excerpt), WhySelected: reasons, Freshness: "current", Confidence: 1, Audience: []string{"assistant", "user"}, Citations: citations, DetailResource: sourceResourceURI(path)}, CompactContent: excerpt, StandardContent: chunk.Text, FullContent: chunk.Text, GraphDistance: 1})
	}
	return out, nil
}

func focusedExcerpt(text string, start, focus int) string {
	if focus <= start {
		return compactSynopsis(firstParagraph([]byte(text)))
	}
	offset := 0
	for line := start; line < focus; line++ {
		next := strings.IndexByte(text[offset:], '\n')
		if next < 0 {
			return compactSynopsis(firstParagraph([]byte(text)))
		}
		offset += next + 1
	}
	end := offset
	for lines := 0; lines < 6 && end < len(text); lines++ {
		next := strings.IndexByte(text[end:], '\n')
		if next < 0 {
			end = len(text)
			break
		}
		end += next + 1
	}
	return compactSynopsis(strings.TrimSpace(text[offset:end]))
}
