package learning

import (
	"context"
	"errors"
	"time"
)

type FoldInput struct {
	Prepared     PreparedEvent
	ID, Scope    string
	AllowRevival bool
	Previous     *Record
	Superseded   *Record
	Config       Config
	Now          time.Time
}

type FoldOutput struct {
	Result  Result
	Records []Record
}

// Fold is the single deterministic transition implementation shared by local
// Engine storage and the global catalog. It never reads sources or persistence.
func Fold(ctx context.Context, in FoldInput) (FoldOutput, error) {
	if err := ctx.Err(); err != nil {
		return FoldOutput{}, err
	}
	if !in.Prepared.validated {
		return FoldOutput{}, errors.New("learning fold requires a prepared event")
	}
	if !validID(in.ID) || in.Scope == "" {
		return FoldOutput{}, errors.New("invalid learning fold identity")
	}
	config, err := normalizeConfig(in.Config)
	if err != nil {
		return FoldOutput{}, err
	}
	event := in.Prepared.Event
	previous := in.Previous
	id, path := in.ID, "learned/"+in.ID+".md"
	result := func(action, reason string) (FoldOutput, error) {
		return FoldOutput{Result: Result{Action: action, ID: id, Reason: reason}}, nil
	}
	if previous != nil && previous.ID != id {
		return FoldOutput{}, errors.New("learning previous record identity mismatch")
	}
	if event.Target != "" && (event.Target != id || previous == nil) {
		return result("rejected", "learned record is not in this project")
	}
	if event.Kind == "feedback" && previous == nil {
		return result("rejected", "feedback requires an existing learned target")
	}
	if previous != nil && (previous.Status == "contested" || previous.Status == "superseded") && !in.AllowRevival {
		return result("ignored", "retired knowledge requires explicit owner revival")
	}
	if previous != nil && previous.Kind == "handoff" {
		if event.Session != "" && event.Session != previous.Session {
			return result("rejected", "handoff belongs to another session")
		}
		if event.Kind != "handoff" && event.Kind != "feedback" {
			return result("rejected", "handoff cannot become project knowledge")
		}
	}
	if event.Kind == "tool_result" && event.Outcome == "success" && event.ExitCode == 0 && previous == nil && event.Cause == "" && event.Fix == "" {
		return result("ignored", "routine successes are not durable lessons")
	}
	if event.Supersedes != "" {
		if in.Superseded == nil || in.Superseded.ID != event.Supersedes || in.Superseded.Scope != in.Scope || in.Superseded.ID == id {
			return result("rejected", "superseded record is not in this project")
		}
	}
	if previous != nil && previous.LastEvent == in.Prepared.eventDigest {
		return FoldOutput{Result: Result{Action: "duplicate", ID: id, Path: path, Status: previous.Status, Trust: previous.Trust}}, nil
	}
	now := in.Now.UTC()
	record := Record{ID: id, Topic: eventTopic(event), Kind: event.Kind, Scope: in.Scope, Session: event.Session, Summary: event.Summary, Content: event.Summary, Status: "provisional", Trust: "agent-suggestion", CreatedAt: now.Format(time.RFC3339), UpdatedAt: now.Format(time.RFC3339), ExpiresAt: now.AddDate(0, 0, config.RetentionDays).Format(time.RFC3339), Observations: 1, LastEvent: in.Prepared.eventDigest, Path: path, Supersedes: event.Supersedes}
	if previous != nil {
		record.CreatedAt = previous.CreatedAt
		record.Observations = previous.Observations + 1
		record.LastFailure = previous.LastFailure
		record.Helpful = previous.Helpful
		if record.Summary == "" {
			record.Summary, record.Content = previous.Summary, previous.Content
		}
		if record.Topic == "" {
			record.Topic = previous.Topic
		}
		if record.Supersedes == "" {
			record.Supersedes = previous.Supersedes
		}
	}
	if event.Kind == "feedback" && previous != nil {
		record.Kind, record.Session, record.ExpiresAt = previous.Kind, previous.Session, previous.ExpiresAt
		if event.Rating == "helpful" {
			record.Helpful++
		}
	}
	if event.Origin == "user" {
		record.Trust = "user-reported"
	}
	if previous != nil && previous.Kind == "handoff" {
		record.Session = previous.Session
	}
	if event.Kind == "tool_result" {
		record.Trust = "tool-observed"
	}
	anchors, allCurrent := event.Evidence, in.Prepared.allCurrent
	record.Evidence = anchors
	if event.Kind == "feedback" && previous != nil && len(anchors) == 0 {
		record.Evidence = previous.Evidence
	}
	if event.Kind == "query" {
		record.Status = "observed"
		if previous != nil && !sameEvidence(previous.Evidence, anchors) {
			record.Observations = 1
		}
		if allCurrent {
			record.Trust = "source-verified"
			if record.Observations >= config.QueryThreshold {
				record.Status = "verified"
			}
		}
	}
	record.Summary, record.Content, record.LastFailure = observationText(event, record.Summary, record.Content, record.LastFailure)
	if event.Kind == "feedback" {
		switch event.Rating {
		case "wrong", "outdated":
			record.Status, record.Trust = "contested", "user-reported"
		case "helpful":
			record.Status, record.Trust = previous.Status, previous.Trust
			// A trusted revival cannot restore a source verification claim from
			// stale historical metadata or an empty helpful vote.
			if in.AllowRevival && (previous.Status == "contested" || previous.Status == "superseded") {
				record.Status, record.Trust = "provisional", "user-reported"
			}
		case "confirmed":
			if allCurrent && len(anchors) > 0 {
				record.Status, record.Trust = "verified", "source-verified"
			} else {
				record.Trust = "user-reported"
			}
		}
	}
	if event.Kind == "handoff" {
		record.ExpiresAt = now.Add(7 * 24 * time.Hour).Format(time.RFC3339)
	}
	if record.Summary == "" {
		record.Summary = record.Topic
	}
	if len(record.Content) > maxSummaryBytes || len(record.Summary) > maxSummaryBytes {
		return FoldOutput{}, errors.New("combined learning content exceeds 4096 bytes")
	}
	out := FoldOutput{}
	if event.Supersedes != "" {
		old := *in.Superseded
		old.Status, old.UpdatedAt = "superseded", now.Format(time.RFC3339)
		out.Records = append(out.Records, old)
	}
	out.Records = append(out.Records, record)
	action := "created"
	if previous != nil {
		action = "updated"
	}
	out.Result = Result{Action: action, ID: id, Path: path, Status: record.Status, Trust: record.Trust}
	return out, nil
}

// observationText is shared by intake size validation and final rendering.
// A prior failure is historical evidence, never an inferred causal explanation.
func observationText(event Event, summary, content, lastFailure string) (string, string, string) {
	if event.Kind == "query" {
		summary = "Navigation recipe: " + event.Query
		content = "Source locations observed for this query. This is navigation evidence, not a claim about runtime correctness."
	}
	if event.Kind == "tool_result" {
		if event.Outcome == "failure" || event.ExitCode != 0 {
			lastFailure = event.Summary
			if lastFailure == "" {
				lastFailure = "Command reported failure: " + event.Command
			}
			content = lastFailure
		}
		if event.Outcome == "success" && event.ExitCode == 0 {
			content = "Command reported success: " + event.Command
			if lastFailure != "" {
				content = "Earlier observation: " + lastFailure + "\n\nLater observation: " + content + "\n\nThe sequence is observed; causality is not inferred."
			}
		}
	}
	if event.Cause != "" {
		content += "\n\nReported cause: " + event.Cause
	}
	if event.Fix != "" {
		content += "\n\nReported remedy: " + event.Fix
	}
	return summary, content, lastFailure
}
