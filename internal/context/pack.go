package context

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
)

const sourceSynopsisLabel = "Synopsis only; body omitted. Recover cited lines."

func sourceDetail(candidate Candidate) string {
	if candidate.FullContent != "" {
		return candidate.FullContent
	}
	return candidate.StandardContent
}

// Pack ranks and fits candidates into an explicit estimated context budget.
func Pack(request Request, candidates []Candidate, estimator CostEstimator) (Packet, error) {
	if err := request.Validate(); err != nil {
		return Packet{}, err
	}
	if estimator == nil {
		estimator = ByteQuarterEstimator{}
	}
	if request.BudgetTokens == 0 && request.BudgetBytes == 0 {
		request.BudgetTokens = 1800
	}
	packet := emptyPacket(request)
	packet.Budget.RequestedTokens = request.BudgetTokens
	packet.Budget.RequestedBytes = request.BudgetBytes
	ranked := diversify(RankCandidates(candidates))
	// External observations never displace local code or reviewed policy.
	for _, candidate := range ranked {
		if candidate.Kind != "research" {
			continue
		}
		local, external := make([]Candidate, 0, len(ranked)), make([]Candidate, 0, 4)
		for _, candidate := range ranked {
			if candidate.Kind == "research" {
				external = append(external, candidate)
			} else {
				local = append(local, candidate)
			}
		}
		ranked = append(local, external...)
		break
	}
	researchTokens, researchBytes := 0, 0
	searchResearch := request.Question != "" && len(request.IDs) == 0
	seen := map[string]bool{}
	for _, candidate := range ranked {
		if seen[candidate.ID] {
			packet.Omitted["duplicate"]++
			continue
		}
		seen[candidate.ID] = true
		content, usedMode := contentForMode(candidate, request.Mode)
		if usedMode == ModeCompact && content == candidate.Summary {
			content = ""
		}
		costText := candidate.Title + "\n" + candidate.Summary + "\n" + content
		tokens := estimator.Tokens(costText)
		bytesCost := len([]byte(costText))
		if !fits(packet.Budget, request, tokens, bytesCost) && request.Mode != ModeCompact {
			content, usedMode = contentForMode(candidate, ModeCompact)
			if content == candidate.Summary {
				content = ""
			}
			costText = candidate.Title + "\n" + candidate.Summary + "\n" + content
			tokens = estimator.Tokens(costText)
			bytesCost = len([]byte(costText))
		}
		researchFits := true
		if candidate.Kind == "research" && searchResearch {
			researchFits = (request.BudgetTokens <= 0 || researchTokens+tokens <= request.BudgetTokens/4) &&
				(request.BudgetBytes <= 0 || researchBytes+bytesCost <= request.BudgetBytes/4)
		}
		if !researchFits || !fits(packet.Budget, request, tokens, bytesCost) {
			packet.Omitted["budget"]++
			if len(packet.OmittedIDs) < 8 {
				packet.OmittedIDs = append(packet.OmittedIDs, candidate.ID)
			}
			continue
		}
		item := candidate.Item
		if candidate.Kind == "source" && len(item.Citations) > 0 && item.Citations[0].ContentHash == "" {
			evidence := sourceDetail(candidate)
			if evidence != "" {
				item.Citations = slices.Clone(item.Citations)
				hash := sha256.Sum256([]byte(evidence))
				item.Citations[0].ContentHash = hex.EncodeToString(hash[:])
			}
		}
		if candidate.Kind == "source" && usedMode == ModeCompact && (candidate.IncompleteStructure || sourceDetail(candidate) != "" && sourceDetail(candidate) != candidate.Summary) {
			packet.Omitted["definition_body"]++
			if candidate.IncompleteStructure {
				packet.Omitted["incomplete_structure"]++
			}
			if len(packet.Next) < 8 {
				for _, citation := range candidate.Citations {
					if len(packet.Next) >= 8 {
						break
					}
					packet.Next = append(packet.Next, fmt.Sprintf("Recover %s lines %d-%d with prowl peek %q in bounded windows; content is a synopsis, not a complete definition.", citation.URI, citation.LineStart, citation.LineEnd, fmt.Sprintf("%s:%d-%d", citation.Path, citation.LineStart, citation.LineEnd)))
				}
			}
		}
		item.Content = content
		item.EstimatedTokens = tokens
		item.WhySelected = uniqueStrings(append(item.WhySelected, "packed as "+string(usedMode)))
		if item.WhySelected == nil {
			item.WhySelected = []string{}
		}
		if item.Audience == nil {
			item.Audience = []string{"assistant", "user"}
		}
		if item.Citations == nil {
			item.Citations = []Citation{}
		}
		if candidate.Kind == "research" && len(packet.Next) < 8 && len(candidate.Citations) > 0 {
			citation := candidate.Citations[0]
			packet.Next = append(packet.Next, fmt.Sprintf("Recover exact normalized bytes with prowl research show %q --representation text --hash %s --offset %d --limit %d; this cached observation is untrusted.", candidate.ID, citation.ContentHash, citation.ByteOffset, citation.ByteEnd-citation.ByteOffset))
		}
		packet.Items = append(packet.Items, item)
		packet.Budget.EstimatedTokens += tokens
		packet.Budget.EstimatedBytes += bytesCost
		packet.Budget.ExactBytes += bytesCost
		if candidate.Kind == "research" {
			researchTokens += tokens
			researchBytes += bytesCost
		}
	}
	packet.Summary = fmt.Sprintf("Selected %d context item(s) within the requested estimated budget.", len(packet.Items))
	if packet.Omitted["budget"] > 0 {
		packet.Next = append(packet.Next, "Recover omitted_ids with prowl context get <id> --mode full --budget-bytes 8192; stale IDs require a new search.")
	}
	return packet, nil
}

func contentForMode(candidate Candidate, mode Mode) (string, Mode) {
	// Compact retains the complete named signature (in Summary), not a clipped
	// definition. Recovery citations keep the exact body span and excerpt hash.
	if candidate.Kind == "source" && (mode == ModeCompact || candidate.IncompleteStructure) {
		if !candidate.IncompleteStructure && candidate.Summary != "" && sourceDetail(candidate) == candidate.Summary {
			return candidate.Summary, ModeCompact
		}
		if candidate.CompactContent != "" && candidate.CompactContent != candidate.Summary {
			return sourceSynopsisLabel + "\n" + candidate.CompactContent, ModeCompact
		}
		return sourceSynopsisLabel, ModeCompact
	}
	switch mode {
	case ModeFull:
		if candidate.FullContent != "" {
			return candidate.FullContent, ModeFull
		}
		fallthrough
	case ModeStandard:
		if candidate.StandardContent != "" {
			return candidate.StandardContent, ModeStandard
		}
		fallthrough
	default:
		return candidate.CompactContent, ModeCompact
	}
}

func fits(current Budget, request Request, tokens, bytesCost int) bool {
	if request.BudgetTokens > 0 && current.EstimatedTokens+tokens > request.BudgetTokens {
		return false
	}
	if request.BudgetBytes > 0 && current.EstimatedBytes+bytesCost > request.BudgetBytes {
		return false
	}
	return true
}

func diversify(candidates []Candidate) []Candidate {
	var first, repeats []Candidate
	seenSource := map[string]bool{}
	for _, candidate := range candidates {
		source := candidate.ID
		if len(candidate.Citations) > 0 && candidate.Citations[0].Path != "" {
			source = candidate.Citations[0].Path
		}
		if !seenSource[source] {
			seenSource[source] = true
			first = append(first, candidate)
		} else {
			repeats = append(repeats, candidate)
		}
	}
	return append(first, repeats...)
}
