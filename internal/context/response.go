package context

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// ResponseBudget covers the entire encoded tool reply, not just evidence text.
// Tokens are explicitly estimates unless a caller supplies its own estimator.
type ResponseBudget struct {
	Bytes     int
	Tokens    int
	Estimator CostEstimator
}

type Encoder func(Packet) ([]byte, error)
type ValueEncoder func(any) ([]byte, error)

func JSONEncoder(packet Packet) ([]byte, error) { return JSONValueEncoder(packet) }
func JSONValueEncoder(value any) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func (budget ResponseBudget) validate() error {
	if budget.Bytes < 0 || budget.Tokens < 0 {
		return fmt.Errorf("response budgets cannot be negative")
	}
	return nil
}
func (budget ResponseBudget) estimator() CostEstimator {
	if budget.Estimator != nil {
		return budget.Estimator
	}
	return ByteQuarterEstimator{}
}
func (budget ResponseBudget) fits(raw []byte) bool {
	return (budget.Bytes == 0 || len(raw) <= budget.Bytes) && (budget.Tokens == 0 || budget.estimator().Tokens(string(raw)) <= budget.Tokens)
}

func updateEvidenceCost(packet *Packet, estimator CostEstimator) {
	packet.Budget.ExactBytes = 0
	packet.Budget.EstimatedBytes = 0
	packet.Budget.EstimatedTokens = 0
	for i := range packet.Items {
		item := &packet.Items[i]
		text := strings.Join([]string{item.Title, item.Summary, item.Content}, "\n")
		item.EstimatedTokens = estimator.Tokens(text)
		packet.Budget.ExactBytes += len(text)
		packet.Budget.EstimatedTokens += item.EstimatedTokens
	}
	packet.Budget.EstimatedBytes = packet.Budget.ExactBytes
}

func wireIdentity(base string, packet *Packet) {
	raw, _ := json.Marshal(struct {
		Base    string
		Items   []Item
		Omitted map[string]int
		IDs     []string
	}{base, packet.Items, packet.Omitted, packet.OmittedIDs})
	sum := sha256.Sum256(raw)
	packet.PacketID = hex.EncodeToString(sum[:16])
}

func reducePacket(packet *Packet) bool {
	if packet.Omitted == nil {
		packet.Omitted = map[string]int{}
	}
	for i := len(packet.Items) - 1; i >= 0; i-- {
		if packet.Items[i].Content != "" && packet.Items[i].Kind != "source" {
			packet.Items[i].Content = ""
			packet.Omitted["response_detail"]++
			return true
		}
		if packet.Items[i].Kind == "source" && packet.Items[i].Content != "" && packet.Items[i].Content != sourceSynopsisLabel {
			packet.Items[i].Content = sourceSynopsisLabel
			packet.Omitted["response_detail"]++
			packet.Next = uniqueStrings(append(packet.Next, "Recover complete source with the item's detail_resource and cited line range; the synopsis is not a complete definition."))
			return true
		}
	}
	if len(packet.OmittedIDs) > 1 {
		packet.OmittedIDs = packet.OmittedIDs[:len(packet.OmittedIDs)-1]
		packet.Omitted["recovery_ids"]++
		return true
	}
	if len(packet.Items) == 0 {
		return false
	}
	last := packet.Items[len(packet.Items)-1]
	packet.Items = packet.Items[:len(packet.Items)-1]
	packet.Summary = fmt.Sprintf("Selected %d context item(s) within the complete response budget.", len(packet.Items))
	packet.Omitted["response_budget"]++
	if len(packet.OmittedIDs) < 8 {
		packet.OmittedIDs = uniqueStrings(append(packet.OmittedIDs, last.ID))
	}
	packet.Next = []string{"prowl context get <omitted_id> --mode full --budget-bytes 8192"}
	return true
}

// EncodeBounded preserves complete citations and recoverable IDs. It first
// removes detail and only then whole low-ranked items; it never cuts encoded text.
func EncodeBounded(packet *Packet, budget ResponseBudget, encode Encoder) ([]byte, error) {
	if err := budget.validate(); err != nil {
		return nil, err
	}
	if encode == nil {
		return nil, fmt.Errorf("response encoder is required")
	}
	base := packet.PacketID
	packet.Budget.ResponseRequestedBytes = budget.Bytes
	packet.Budget.ResponseRequestedTokens = budget.Tokens
	for {
		updateEvidenceCost(packet, budget.estimator())
		wireIdentity(base, packet)
		var raw []byte
		var err error
		settled := false
		for settle := 0; settle < 8; settle++ {
			raw, err = encode(*packet)
			if err != nil {
				return nil, err
			}
			n := len(raw)
			tokens := budget.estimator().Tokens(string(raw))
			if packet.Budget.ResponseBytes == n && packet.Budget.ResponseEstimatedTokens == tokens {
				settled = true
				break
			}
			packet.Budget.ResponseBytes = n
			packet.Budget.ResponseEstimatedTokens = tokens
		}
		if !settled {
			return nil, fmt.Errorf("response encoder costs did not converge")
		}
		if budget.fits(raw) {
			return raw, nil
		}
		if !reducePacket(packet) {
			return nil, fmt.Errorf("response budget too small: metadata needs %d bytes (estimated %d tokens)", len(raw), budget.estimator().Tokens(string(raw)))
		}
	}
}

// BatchResult keeps every query visible even when shared evidence is deduplicated.
type BatchResult struct {
	SchemaVersion   string   `json:"schema_version"`
	Generation      string   `json:"generation,omitempty"`
	Packets         []Packet `json:"packets"`
	ResponseBytes   int      `json:"response_bytes"`
	EstimatedTokens int      `json:"estimated_tokens"`
	RequestedBytes  int      `json:"requested_bytes,omitempty"`
	RequestedTokens int      `json:"requested_tokens,omitempty"`
}

func deduplicatePackets(packets []Packet) []Packet {
	out := make([]Packet, len(packets))
	seen := map[string]struct {
		query   int
		content string
	}{}
	for i, packet := range packets {
		out[i] = packet
		out[i].Items = append([]Item(nil), packet.Items...)
		for j, item := range out[i].Items {
			if prior, ok := seen[item.ID]; ok && (prior.content == item.Content || item.Content != "" && strings.Contains(prior.content, item.Content)) {
				out[i].Items[j] = Item{ID: item.ID, Kind: "reference", Title: item.Title, Summary: fmt.Sprintf("Evidence in query %d", prior.query+1), DetailResource: item.DetailResource, Freshness: item.Freshness}
			} else {
				seen[item.ID] = struct {
					query   int
					content string
				}{i, item.Content}
			}
		}
	}
	return out
}

func EncodeBatch(packets []Packet, budget ResponseBudget, encode ValueEncoder) (BatchResult, []byte, error) {
	if err := budget.validate(); err != nil {
		return BatchResult{}, nil, err
	}
	if encode == nil {
		return BatchResult{}, nil, fmt.Errorf("batch encoder is required")
	}
	work := make([]Packet, len(packets))
	bases := make([]string, len(packets))
	for i, p := range packets {
		work[i] = p
		work[i].Items = append([]Item(nil), p.Items...)
		work[i].Omitted = map[string]int{}
		for key, n := range p.Omitted {
			work[i].Omitted[key] = n
		}
		work[i].OmittedIDs = append([]string(nil), p.OmittedIDs...)
		bases[i] = p.PacketID
	}
	result := BatchResult{SchemaVersion: "prowl.batch/v1", RequestedBytes: budget.Bytes, RequestedTokens: budget.Tokens}
	if len(packets) > 0 {
		result.Generation = packets[0].Generation
	}
	for {
		result.Packets = deduplicatePackets(work)
		for i := range result.Packets {
			updateEvidenceCost(&result.Packets[i], budget.estimator())
			wireIdentity(bases[i], &result.Packets[i])
		}
		var raw []byte
		var err error
		settled := false
		for settle := 0; settle < 8; settle++ {
			raw, err = encode(result)
			if err != nil {
				return result, nil, err
			}
			n := len(raw)
			tokens := budget.estimator().Tokens(string(raw))
			if result.ResponseBytes == n && result.EstimatedTokens == tokens {
				settled = true
				break
			}
			result.ResponseBytes = n
			result.EstimatedTokens = tokens
		}
		if !settled {
			return result, nil, fmt.Errorf("batch encoder costs did not converge")
		}
		if budget.fits(raw) {
			return result, raw, nil
		}
		reduced := false
		for i := len(work) - 1; i >= 0; i-- {
			if reducePacket(&work[i]) {
				reduced = true
				break
			}
		}
		if !reduced {
			return result, nil, fmt.Errorf("shared response budget too small: batch metadata needs %d bytes", len(raw))
		}
	}
}
