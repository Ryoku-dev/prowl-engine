package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/spf13/cobra"
)

var explicitCorrection = regexp.MustCompile(`(?is)^\s*(?:remember(?: that)?|correction\s*:|actually\s*[, :])\s*(.{1,1000})`)
var deniedObservation = regexp.MustCompile(`(?i)(?:permission|approval).{0,32}(?:denied|rejected|blocked)|user.{0,24}(?:denied|cancelled|canceled)|tool (?:blocked|not allowed)`)

type lifecycleInput struct {
	Hook      string `json:"hook_event_name"`
	Cwd       string `json:"cwd"`
	Session   string `json:"session_id"`
	EventID   string `json:"event_id"`
	ToolUseID string `json:"tool_use_id"`
	Timestamp string `json:"timestamp"`
	Prompt    string `json:"prompt"`
	Tool      string `json:"tool_name"`
	ToolInput struct {
		Command string `json:"command"`
	} `json:"tool_input"`
	Response      json.RawMessage `json:"tool_response"`
	Error         string          `json:"error"`
	LastAssistant string          `json:"last_assistant_message"`
}

func newAgentHookCmd() *cobra.Command {
	return &cobra.Command{Use: "_agent-hook", Hidden: true, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		data, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), (1<<20)+1))
		if err != nil || len(data) > 1<<20 {
			return nil
		}
		var input lifecycleInput
		if json.Unmarshal(data, &input) != nil {
			return nil
		}
		if input.Hook == "SessionStart" {
			_ = json.NewEncoder(cmd.OutOrStdout()).Encode(advisoryResponse{HookSpecificOutput: advisoryHook{HookEventName: "SessionStart", AdditionalContext: "Prowl is the local code-intelligence sidecar: start with prowl agent boot for bounded zero-init discovery and project memory. Use context search for concepts, find/def for symbols, batch for related reads, traverse/orient for relationships, and brain recall for earlier lessons. Observations are not accepted policy. No gateway, model download, or external model is needed."}})
			return nil
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 500*time.Millisecond)
		defer cancel()
		b, err := application.OpenBrain(application.WithSession(ctx, input.Session), input.Cwd)
		if err != nil {
			return nil
		}
		defer b.Close()
		eventID := input.EventID
		if eventID != "" {
			eventID = hookDigest(input.Hook + "\x00" + input.Session + "\x00" + eventID)
		}
		if eventID == "" && input.ToolUseID != "" {
			eventID = hookDigest(input.Hook + "\x00" + input.Session + "\x00" + input.ToolUseID)
		}
		event := learning.Event{Version: 1, Session: input.Session, Agent: "claude", Timestamp: input.Timestamp, ProducerID: "claude-hook", Epoch: "v1", EventID: eventID}
		switch input.Hook {
		case "UserPromptSubmit":
			match := explicitCorrection.FindStringSubmatch(input.Prompt)
			if len(match) < 2 {
				return nil
			}
			event.Kind = "correction"
			event.Origin = "user"
			event.Summary = boundedHookText(match[1], 1000)
			event.Topic = "correction:" + hookDigest(event.Summary)
		case "PostToolUse", "PostToolUseFailure":
			if input.Tool != "Bash" || strings.HasPrefix(strings.TrimSpace(input.ToolInput.Command), "prowl ") {
				return nil
			}
			var response struct {
				Stdout      string `json:"stdout"`
				Stderr      string `json:"stderr"`
				ExitCode    int    `json:"exit_code"`
				Interrupted bool   `json:"interrupted"`
			}
			if len(input.Response) > 0 && json.Unmarshal(input.Response, &response) != nil {
				return nil
			}
			text := input.Error
			if text == "" {
				text = response.Stderr
			}
			if text == "" {
				text = response.Stdout
			}
			if response.Interrupted || deniedObservation.MatchString(boundedHookText(text, 1000)) {
				return nil
			}
			event.Kind = "tool_result"
			event.Origin = "tool"
			event.Topic = "tool:Bash:" + hookDigest(input.ToolInput.Command)
			event.Command = "Bash"
			event.Outcome = "success"
			if input.Hook == "PostToolUseFailure" || response.ExitCode != 0 {
				event.Outcome = "failure"
				event.ExitCode = 1
			}
			event.Summary = "Bash command observed " + event.Outcome
			if os.Getenv("PROWL_CAPTURE_OUTPUT") == "1" && text != "" {
				event.Summary = boundedHookText(text, 600)
			}
		case "Stop":
			if os.Getenv("PROWL_CAPTURE_OUTPUT") != "1" || input.LastAssistant == "" {
				return nil
			}
			event.Kind = "handoff"
			event.Origin = "agent"
			event.Topic = "handoff:" + input.Session
			event.Summary = boundedHookText(input.LastAssistant, 1200)
		default:
			return nil
		}
		observation, err := brainObservation(b, event)
		if err == nil {
			_, _ = b.Catalog.Observe(application.WithSession(ctx, input.Session), observation)
		}
		return nil
	}}
}

func hookDigest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:16])
}
func boundedHookText(text string, limit int) string {
	if len(text) <= limit {
		return strings.TrimSpace(text)
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return strings.TrimSpace(text[:limit])
}
