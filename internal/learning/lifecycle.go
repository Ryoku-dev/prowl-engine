package learning

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/knowledge/okfv01"
	"github.com/neur0map/prowl/internal/store"
)

// Eligible excludes observations that should not be injected as reusable advice.
// Accepted human documents are not governed by automatic-record retention.
func Eligible(doc *knowledge.Document, sourceRoot string, now time.Time) bool {
	record, automatic := AutomaticRecord(doc)
	if !automatic {
		return doc == nil || doc.Prowl.Source != "automatic"
	}
	if record.Path != "learned/"+record.ID+".md" || filepath.ToSlash(doc.Path) != record.Path {
		return false
	}
	if value := strings.ToLower(os.Getenv("PROWL_LEARNING")); value == "off" || value == "false" || value == "0" {
		return false
	}
	if record.Kind == "handoff" && record.Session != "" && record.Session != os.Getenv("PROWL_SESSION_ID") {
		return false
	}
	if record.Scope != Scope(sourceRoot) || record.Status == "observed" || record.Status == "contested" || record.Status == "superseded" {
		return false
	}
	if record.ExpiresAt != "" {
		expiry, err := time.Parse(time.RFC3339, record.ExpiresAt)
		if err != nil || !now.Before(expiry) {
			return false
		}
	}
	return true
}

func (engine *Engine) readRecords() ([]Record, error) {
	root, err := os.OpenRoot(engine.options.KnowledgeRoot)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return engine.records(knowledge.NewPinnedRepository(root, okfv01.Codec{}))
}

func (engine *Engine) freshness(record Record) string {
	if record.ExpiresAt != "" {
		expiry, err := time.Parse(time.RFC3339, record.ExpiresAt)
		if err != nil || !engine.options.Now().Before(expiry) {
			return "expired"
		}
	}
	if len(record.Evidence) == 0 {
		return "unverified"
	}
	for _, e := range record.Evidence {
		check := knowledge.CheckAnchorResolved(engine.options.SourceRoot, knowledge.Anchor{Path: e.Path, LineStart: e.LineStart, LineEnd: e.LineEnd, Symbol: e.Symbol, ContentHash: e.ContentHash}, engine.options.Resolve)
		if check.Status != knowledge.AnchorCurrent && check.Status != knowledge.AnchorMoved {
			return "stale"
		}
	}
	return "current"
}

func (engine *Engine) Recall(ctx context.Context, request RecallRequest) ([]Record, error) {
	if !engine.config.Enabled {
		return []Record{}, nil
	}
	if request.Limit == 0 {
		request.Limit = 5
	}
	if request.Limit < 1 || request.Limit > 100 {
		return nil, errors.New("learning recall limit must be 1 to 100")
	}
	if err := validateText(request.Query); err != nil {
		return nil, err
	}
	if request.Session == "" {
		request.Session = os.Getenv("PROWL_SESSION_ID")
	}
	records, err := engine.readRecords()
	if err != nil {
		return nil, err
	}
	superseded := map[string]bool{}
	for _, r := range records {
		if engine.freshness(r) != "expired" && r.Status != "contested" && r.Supersedes != "" {
			superseded[r.Supersedes] = true
		}
	}
	type scored struct {
		record Record
		score  int
	}
	var ranked []scored
	terms := strings.Fields(normalized(request.Query))
	for _, record := range records {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if superseded[record.ID] || record.Status == "observed" || record.Status == "contested" || record.Status == "superseded" {
			continue
		}
		if record.Kind == "handoff" && record.Session != "" && record.Session != request.Session {
			continue
		}
		record.Freshness = engine.freshness(record)
		if record.Freshness == "expired" || record.Freshness == "stale" && !request.IncludeStale {
			continue
		}
		score := 0
		haystack := normalized(record.Topic + " " + record.Summary + " " + record.Content)
		for _, term := range terms {
			if strings.Contains(haystack, term) {
				score++
			}
		}
		if len(terms) > 0 && score == 0 {
			continue
		}
		if record.Status == "verified" {
			score += 2
		}
		if record.Freshness == "current" {
			score++
		}
		score += min(record.Helpful, 4)
		ranked = append(ranked, scored{record, score})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		if ranked[i].record.UpdatedAt != ranked[j].record.UpdatedAt {
			return ranked[i].record.UpdatedAt > ranked[j].record.UpdatedAt
		}
		return ranked[i].record.ID < ranked[j].record.ID
	})
	if len(ranked) > request.Limit {
		ranked = ranked[:request.Limit]
	}
	out := make([]Record, 0, len(ranked))
	for _, entry := range ranked {
		out = append(out, entry.record)
	}
	return out, nil
}

func (engine *Engine) Handoff(ctx context.Context, request HandoffRequest) ([]Record, error) {
	return engine.Recall(ctx, RecallRequest{Limit: request.Limit, Session: request.Session})
}

func (engine *Engine) Status(ctx context.Context) (Status, error) {
	status := Status{Enabled: engine.config.Enabled, Scope: engine.scope}
	records, err := engine.readRecords()
	if err != nil {
		return status, err
	}
	for _, r := range records {
		if err := ctx.Err(); err != nil {
			return status, err
		}
		status.Records++
		if r.Status == "verified" {
			status.Verified++
		} else {
			status.Provisional++
		}
		switch engine.freshness(r) {
		case "expired":
			status.Expired++
		case "stale":
			status.Stale++
		}
	}
	return status, nil
}

func (engine *Engine) Forget(ctx context.Context, request ForgetRequest) ([]Result, error) {
	if !request.All && len(request.IDs) == 0 && strings.TrimSpace(request.Topic) == "" && !request.Secrets {
		return nil, errors.New("forget requires IDs, a topic, --all, or --secrets")
	}
	for _, id := range request.IDs {
		if !validID(id) {
			return nil, errors.New("invalid learned record ID")
		}
	}
	if err := validateText(request.Topic); err != nil {
		return nil, err
	}
	database, err := store.Open(engine.options.DatabasePath)
	if err != nil {
		return nil, err
	}
	defer database.Close()
	results := make([]Result, 0)
	var removed []string
	err = database.WithLocalMutation(ctx, "learning", func() error {
		repo, root, err := engine.repository()
		if err != nil {
			return err
		}
		defer root.Close()
		records, err := engine.records(repo)
		if err != nil {
			return err
		}
		wanted := map[string]bool{}
		for _, id := range request.IDs {
			wanted[id] = true
		}
		for _, record := range records {
			match := request.All || wanted[record.ID] || request.Topic != "" && strings.Contains(normalized(record.Topic+" "+record.Content), normalized(request.Topic))
			if request.Secrets {
				match = validateText(record.Summary+"\n"+record.Content) != nil
			}
			if !match {
				continue
			}
			if err := root.Remove(record.Path); err != nil && !os.IsNotExist(err) {
				return err
			}
			removed = append(removed, record.ID)
			results = append(results, Result{Action: "forgotten", ID: record.ID})
		}
		return nil
	})
	if err != nil {
		return results, err
	}
	if err := database.PurgeKnowledgeConcepts(ctx, removed); err != nil {
		return results, err
	}
	if engine.options.OnChange != nil && len(removed) > 0 {
		engine.options.OnChange(removed)
	}
	return results, nil
}

func (engine *Engine) Consolidate(ctx context.Context) ([]Result, error) {
	if !engine.config.Enabled {
		return []Result{{Action: "disabled"}}, nil
	}
	records, err := engine.readRecords()
	if err != nil {
		return nil, err
	}
	var expired []string
	for _, record := range records {
		if engine.freshness(record) == "expired" {
			expired = append(expired, record.ID)
		}
	}
	if len(expired) == 0 {
		return []Result{}, nil
	}
	return engine.Forget(ctx, ForgetRequest{IDs: expired, Purge: true})
}
