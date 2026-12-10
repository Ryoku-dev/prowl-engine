package learning

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/neur0map/prowl/internal/boundedio"
	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/parse/extract"
)

// PrepareOptions binds untrusted source paths to their originating workspace.
// Now is available to callers for a consistent clock; it never replaces a
// producer timestamp or becomes part of replay identity.
type PrepareOptions struct {
	SourceRoot string
	Resolve    knowledge.SymbolResolver
	Now        time.Time
}

// PreparedEvent must come from Prepare, not from deserializing its public fields.
// The private state captures evidence validation without making Fold perform IO.
type PreparedEvent struct {
	Event       Event
	TopicKey    string
	validated   bool
	allCurrent  bool
	eventDigest string
}

// Prepare validates and minimizes an event before a caller retains any payload.
// Every unsuccessful return contains an empty PreparedEvent and safe diagnostics.
func Prepare(ctx context.Context, event Event, opts PrepareOptions) (PreparedEvent, Result, error) {
	if err := ctx.Err(); err != nil {
		return PreparedEvent{}, Result{}, err
	}
	if event.Version != 0 && event.Version != 1 {
		return PreparedEvent{}, Result{}, errors.New("unsupported learning event version")
	}
	switch event.Kind {
	case "correction", "tool_result", "feedback", "handoff", "query", "lesson":
	default:
		return PreparedEvent{}, Result{}, errors.New("unknown learning event kind")
	}
	for _, field := range []string{event.Project, event.Session, event.Agent, event.Origin, event.Topic, event.Query, event.Command, event.Summary, event.Outcome, event.Cause, event.Fix, event.Target, event.Rating, event.Supersedes, event.Timestamp, event.ProducerID, event.Epoch, event.EventID} {
		if err := validateText(field); err != nil {
			return PreparedEvent{}, Result{Action: "rejected", Reason: err.Error()}, nil
		}
	}
	if event.Project != "" {
		if opts.SourceRoot == "" || Scope(event.Project) != Scope(opts.SourceRoot) {
			return PreparedEvent{}, Result{Action: "rejected", Reason: "project scope mismatch"}, nil
		}
		// Project remains a source location, never an opaque owner credential.
		event.Project = opts.SourceRoot
	}
	if event.Timestamp != "" {
		if _, err := time.Parse(time.RFC3339, event.Timestamp); err != nil {
			return PreparedEvent{}, Result{}, errors.New("invalid learning event timestamp")
		}
	}
	if event.Target != "" && !validID(event.Target) {
		return PreparedEvent{}, Result{Action: "rejected", Reason: "invalid learned record ID"}, nil
	}
	if event.Supersedes != "" && !validID(event.Supersedes) {
		return PreparedEvent{}, Result{Action: "rejected", Reason: "invalid superseded record ID"}, nil
	}
	if event.Kind == "feedback" {
		switch event.Rating {
		case "helpful", "confirmed", "wrong", "outdated":
		default:
			return PreparedEvent{}, Result{}, errors.New("feedback rating must be helpful, confirmed, wrong, or outdated")
		}
	}
	anchors, current, err := CheckEvidence(ctx, event.Evidence, opts)
	if err != nil {
		if ctx.Err() != nil {
			return PreparedEvent{}, Result{}, ctx.Err()
		}
		return PreparedEvent{}, Result{Action: "rejected", Reason: err.Error()}, nil
	}
	event.Evidence = anchors
	topic := eventTopic(event)
	if strings.TrimSpace(topic) == "" && event.Target == "" {
		return PreparedEvent{}, Result{Action: "ignored", Reason: "no durable topic supplied"}, nil
	}
	if event.Kind == "query" && len(anchors) == 0 {
		return PreparedEvent{}, Result{Action: "ignored", Reason: "navigation observations require source evidence"}, nil
	}
	summary, content, _ := observationText(event, event.Summary, event.Summary, "")
	if summary == "" {
		summary = topic
	}
	if len(summary) > maxSummaryBytes || len(content) > maxSummaryBytes {
		return PreparedEvent{}, Result{Action: "rejected", Reason: "combined learning content exceeds 4096 bytes"}, nil
	}
	encoded, err := json.Marshal(event)
	if err != nil {
		return PreparedEvent{}, Result{}, errors.New("invalid learning event")
	}
	return PreparedEvent{Event: event, TopicKey: normalized(topic), validated: true, allCurrent: current, eventDigest: digest(string(encoded))}, Result{Action: "prepared"}, nil
}

func eventTopic(event Event) string {
	for _, topic := range []string{event.Topic, event.Command, event.Query, event.Summary} {
		if topic != "" {
			return topic
		}
	}
	return ""
}

// CheckEvidence validates all anchors against the bound origin, retaining only
// relative locations and hashes. Mismatching supplied hashes remain mismatches.
// Errors never contain paths, symbols, source bytes or underlying OS excerpts.
func CheckEvidence(ctx context.Context, evidence []Evidence, opts PrepareOptions) ([]Evidence, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if len(evidence) > 8 {
		return nil, false, errors.New("at most eight evidence anchors are retained")
	}
	if len(evidence) == 0 {
		return nil, false, nil
	}
	// Validate every payload before opening any source file.
	for _, e := range evidence {
		for _, field := range []string{e.Path, e.Symbol, e.ContentHash} {
			if err := validateText(field); err != nil {
				return nil, false, err
			}
		}
		if e.ContentHash != "" {
			if !validEvidenceHash(e.ContentHash) {
				return nil, false, errors.New("invalid evidence content hash")
			}
		}
	}
	root, err := os.OpenRoot(opts.SourceRoot)
	if err != nil {
		return nil, false, errors.New("evidence source root is unavailable")
	}
	defer root.Close()
	resolve := opts.Resolve
	if resolve == nil {
		resolve = extract.SymbolRange
	}
	out := make([]Evidence, 0, len(evidence))
	current := true
	for _, e := range evidence {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		if filepath.IsAbs(e.Path) {
			rel, err := filepath.Rel(opts.SourceRoot, e.Path)
			if err != nil {
				return nil, false, errors.New("evidence escapes project")
			}
			e.Path = rel
		}
		e.Path = filepath.ToSlash(filepath.Clean(e.Path))
		if e.Path == "." || e.Path == ".." || strings.HasPrefix(e.Path, "../") || filepath.IsAbs(e.Path) {
			return nil, false, errors.New("evidence escapes project")
		}
		file, err := boundedio.OpenRegular(root, e.Path)
		if err != nil {
			return nil, false, errors.New("evidence is not readable")
		}
		data, readErr := io.ReadAll(io.LimitReader(file, (2<<20)+1))
		file.Close()
		if readErr != nil {
			return nil, false, errors.New("evidence is not readable")
		}
		if len(data) > 2<<20 {
			return nil, false, errors.New("evidence file exceeds 2 MiB")
		}
		if e.Symbol != "" {
			start, end, ok := resolve(e.Path, data, e.Symbol)
			if !ok {
				return nil, false, errors.New("evidence symbol not found")
			}
			e.LineStart, e.LineEnd = start, end
		}
		if e.LineStart < 1 {
			e.LineStart = 1
		}
		if e.LineEnd < e.LineStart {
			e.LineEnd = e.LineStart
		}
		hash, err := knowledge.HashRegion(data, e.LineStart, e.LineEnd)
		if err != nil {
			return nil, false, errors.New("invalid evidence line range")
		}
		if e.ContentHash != "" && e.ContentHash != hash {
			current = false
		}
		if e.ContentHash == "" {
			e.ContentHash = hash
		}
		out = append(out, e)
	}
	return out, current, nil
}

func validEvidenceHash(hash string) bool {
	if !strings.HasPrefix(hash, "sha256:") || len(hash) != 71 {
		return false
	}
	_, err := hex.DecodeString(hash[7:])
	return err == nil
}
