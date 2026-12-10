package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/spf13/cobra"
)

func writeAgentValue(command *cobra.Command, value any) error {
	format, err := resolveFormat(command, command.OutOrStdout())
	if err != nil {
		return err
	}
	text, err := formatValue(value, format)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(command.OutOrStdout(), text)
	return err
}

func importCommandLegacy(cmd *cobra.Command, b *application.Brain) (bool, error) {
	if b.Workspace == nil || b.Workspace.LegacyPath == "" {
		return false, nil
	}
	result, err := b.Catalog.ImportLegacy(cmd.Context(), brain.LegacyImportRequest{Owner: b.Owner, KnowledgeRoot: b.Workspace.Knowledge, DatabasePath: b.Workspace.LegacyDB, Budget: brain.Budget{MaxNotes: 32, MaxEvents: 64, MaxBytes: 512 << 10, MaxDuration: 200 * time.Millisecond}})
	if errors.Is(err, brain.ErrPolicy) {
		return false, nil
	}
	return result.More, err
}

func decodeLearningEvents(reader io.Reader) ([]learning.Event, error) {
	data, err := io.ReadAll(io.LimitReader(reader, (1<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > 1<<20 {
		return nil, fmt.Errorf("learning input exceeds 1 MiB")
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return nil, fmt.Errorf("learning event required")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var events []learning.Event
	if data[0] == '[' {
		if err = decoder.Decode(&events); err != nil {
			return nil, fmt.Errorf("invalid learning JSON input")
		}
		var extra any
		if decoder.Decode(&extra) != io.EOF {
			return nil, fmt.Errorf("unexpected trailing learning JSON")
		}
	} else {
		for {
			var event learning.Event
			err = decoder.Decode(&event)
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("invalid learning JSON input")
			}
			events = append(events, event)
			if len(events) > 256 {
				return nil, fmt.Errorf("learning input exceeds 256 events")
			}
		}
	}
	if len(events) == 0 || len(events) > 256 {
		return nil, fmt.Errorf("learning input requires 1 to 256 events")
	}
	return events, nil
}

func newLearnCmd() *cobra.Command {
	command := &cobra.Command{Use: "learn", Short: "Retain event-v1 observations in the global brain; never execute event commands"}
	command.PersistentFlags().Int("response-bytes", 8192, "complete encoded memory reply byte budget")
	command.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		n := brainResponseBytes(cmd)
		if n < 256 || n > 1<<20 {
			return fmt.Errorf("response-bytes must be between 256 and 1048576")
		}
		return nil
	}
	var admission string
	ingest := &cobra.Command{Use: "ingest", Short: "Ingest bounded event-v1 JSON/JSONL from stdin into the global catalog", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		events, err := decodeLearningEvents(cmd.InOrStdin())
		if err != nil {
			return err
		}
		b, err := openCommandBrain(cmd)
		if err != nil {
			return err
		}
		defer b.Close()
		if err = requireBrainOwner(b); err != nil {
			return err
		}
		if _, err = importCommandLegacy(cmd, b); err != nil {
			return err
		}
		results := make([]learning.Result, 0, len(events))
		for _, event := range events {
			if event.Session == "" {
				event.Session = application.SessionID(cmd.Context())
			}
			observation, err := brainObservation(b, event)
			if err != nil {
				return err
			}
			observation.Admission = admission
			receipt, err := b.Catalog.Observe(application.WithSession(cmd.Context(), event.Session), observation)
			if err != nil {
				return err
			}
			result := learning.Result{Action: receipt.State}
			if receipt.Result != nil {
				result = *receipt.Result
			}
			if receipt.State == "duplicate" {
				result.Action = "duplicate"
			}
			if len(receipt.Refs) > 0 {
				result.ID = receipt.Refs[0].String()
			}
			results = append(results, result)
		}
		return writeBrainValue(cmd, results)
	}}
	ingest.Flags().StringVar(&admission, "admission", "", "explicit owner-issued admission for a reenabled topic; never inferred from event origin")
	status := &cobra.Command{Use: "status", Short: "Show automatic-learning compatibility metadata from the global catalog", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		b, err := openCommandBrain(cmd)
		if err != nil {
			return err
		}
		defer b.Close()
		if err = requireBrainOwner(b); err != nil {
			return err
		}
		if _, err = importCommandLegacy(cmd, b); err != nil {
			return err
		}
		status, err := b.Catalog.Status(cmd.Context(), b.Access(cmd.Context()))
		if err != nil {
			return err
		}
		return writeBrainValue(cmd, learning.Status{Enabled: status.Enabled, Scope: learning.StableScope(b.Owner.ProjectID, b.Owner.WorktreeID), Records: status.Automatic, Provisional: status.Provisional, Verified: status.Verified, Expired: status.Expired, Stale: status.Stale})
	}}
	recall := newBrainRecallCmd("recall")
	handoff := newBrainRecallCmd("handoff")
	handoff.Use = "handoff"
	handoff.Args = cobra.NoArgs
	handoff.Short = "Return a bounded current-owner handoff with exact session isolation"
	forget := newBrainForgetCmd()
	consolidate := newBrainMaintainCmd("consolidate")
	command.AddCommand(ingest, status, recall, handoff, forget, consolidate)
	return command
}

// Keep event-v1 recall fields while changing IDs and recovery to canonical refs.
func writeLearnRecall(cmd *cobra.Command, result brain.RecallResult) error {
	records := make([]learning.Record, 0, len(result.Memories))
	for _, m := range result.Memories {
		var record learning.Record
		if m.Record != nil {
			record = *m.Record
		} else {
			v := memoryView(m)
			record = learning.Record{Topic: v.Title, Kind: "durable", Status: "durable", Trust: v.Trust, Summary: v.Summary, Freshness: v.Freshness}
		}
		record.ID = m.Ref.String()
		records = append(records, record)
	}
	out := struct {
		learning.RecallView
		More     bool   `json:"more"`
		Recovery string `json:"recovery,omitempty"`
		Notice   string `json:"notice"`
	}{RecallView: learning.Project(records), More: result.More, Notice: brainNotice}
	session := application.SessionID(cmd.Context())
	for i := range out.Records {
		out.Records[i].Recovery = memoryRecovery(out.Records[i].ID, session)
	}
	if out.More {
		out.Recovery = "prowl learn recall --response-bytes 1048576"
	}
	return writeBoundedAgentValue(cmd, &out, brainResponseBytes(cmd), func() bool {
		if len(out.Records) == 0 {
			return false
		}
		recovery := out.Records[len(out.Records)-1].Recovery
		if !out.RecallView.Reduce() {
			return false
		}
		out.More = true
		out.Recovery = recovery
		return true
	})
}
