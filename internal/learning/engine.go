package learning

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
	"github.com/neur0map/prowl/internal/boundedio"
	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/knowledge/okfv01"
	"github.com/neur0map/prowl/internal/parse/extract"
	"github.com/neur0map/prowl/internal/redact"
	"github.com/neur0map/prowl/internal/store"
	"github.com/neur0map/prowl/internal/workspace"
	"gopkg.in/yaml.v3"
)

const MaxEventBytes = 1 << 20
const MaxEvents = 200
const maxSummaryBytes = 4096

type Engine struct {
	options Options
	config  Config
	scope   string
}

func Scope(root string) string {
	absolute, err := filepath.Abs(root)
	if err == nil {
		root = absolute
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	sum := sha256.Sum256([]byte(filepath.Clean(root)))
	return hex.EncodeToString(sum[:16])
}

func ForWorkspace(ws *workspace.Workspace) (*Engine, error) {
	return New(Options{SourceRoot: ws.Root, KnowledgeRoot: ws.Knowledge, ConfigPath: filepath.Join(ws.Path, "learning.toml"), DatabasePath: ws.DB, Resolve: extract.SymbolRange})
}

func New(options Options) (*Engine, error) {
	if options.SourceRoot == "" || options.KnowledgeRoot == "" {
		return nil, errors.New("learning requires source and knowledge roots")
	}
	root, err := filepath.Abs(options.SourceRoot)
	if err != nil {
		return nil, err
	}
	options.SourceRoot = root
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.Resolve == nil {
		options.Resolve = extract.SymbolRange
	}
	if options.DatabasePath == "" {
		options.DatabasePath = filepath.Join(filepath.Dir(options.KnowledgeRoot), "index.db")
	}
	config := Config{Enabled: true, MaxRecords: 2000, RetentionDays: 90, QueryThreshold: 2}
	if options.ConfigPath != "" {
		parent, err := os.OpenRoot(filepath.Dir(options.ConfigPath))
		if err != nil {
			return nil, err
		}
		file, err := boundedio.OpenRegular(parent, filepath.Base(options.ConfigPath))
		if err == nil {
			data, readErr := io.ReadAll(io.LimitReader(file, 65537))
			file.Close()
			if readErr != nil {
				parent.Close()
				return nil, readErr
			}
			if len(data) > 65536 {
				parent.Close()
				return nil, errors.New("learning config exceeds 64 KiB")
			}
			metadata, decodeErr := toml.Decode(string(data), &config)
			if decodeErr != nil {
				parent.Close()
				return nil, decodeErr
			}
			if len(metadata.Undecoded()) > 0 {
				parent.Close()
				return nil, fmt.Errorf("unknown learning setting %s", metadata.Undecoded()[0])
			}
		} else if !os.IsNotExist(err) {
			parent.Close()
			return nil, err
		}
		parent.Close()
	}
	if value := strings.ToLower(os.Getenv("PROWL_LEARNING")); value == "off" || value == "0" || value == "false" {
		config.Enabled = false
	}
	if config.MaxRecords < 1 || config.MaxRecords > 20000 || config.RetentionDays < 1 || config.RetentionDays > 3650 || config.QueryThreshold < 2 || config.QueryThreshold > 20 {
		return nil, errors.New("invalid learning limits")
	}
	return &Engine{options: options, config: config, scope: Scope(root)}, nil
}

func (engine *Engine) repository() (*knowledge.Repository, *os.Root, error) {
	parent, err := os.OpenRoot(filepath.Dir(engine.options.KnowledgeRoot))
	if err != nil {
		return nil, nil, err
	}
	defer parent.Close()
	name := filepath.Base(engine.options.KnowledgeRoot)
	if err := parent.MkdirAll(name, 0700); err != nil {
		return nil, nil, err
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, nil, err
	}
	if err := root.MkdirAll("learned", 0700); err != nil {
		root.Close()
		return nil, nil, err
	}
	if _, err := root.Stat("learned/.gitignore"); os.IsNotExist(err) {
		file, err := root.OpenFile("learned/.gitignore", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			root.Close()
			return nil, nil, err
		}
		_, writeErr := file.WriteString("*\n")
		closeErr := file.Close()
		if writeErr != nil || closeErr != nil {
			root.Close()
			return nil, nil, errors.Join(writeErr, closeErr)
		}
	}
	return knowledge.NewPinnedRepository(root, okfv01.Codec{}), root, nil
}

func normalized(text string) string { return strings.Join(strings.Fields(strings.ToLower(text)), " ") }
func digest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:16])
}
func (engine *Engine) id(topic string) string {
	return "auto_" + digest(engine.scope+"\x00"+normalized(topic))
}
func validID(id string) bool {
	if !strings.HasPrefix(id, "auto_") || len(id) != 37 {
		return false
	}
	_, err := hex.DecodeString(id[5:])
	return err == nil
}

func validateText(text string) error {
	if !utf8.ValidString(text) {
		return errors.New("learning input must be UTF-8")
	}
	if len(text) > maxSummaryBytes {
		return errors.New("learning field exceeds 4096 bytes")
	}
	for _, r := range text {
		if unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' {
			return errors.New("learning field contains control characters")
		}
	}
	if _, count := redact.Text(text); count > 0 {
		return errors.New("secret-shaped content is not retained")
	}
	return nil
}

func (engine *Engine) IngestReader(ctx context.Context, reader io.Reader) ([]Result, error) {
	data, err := io.ReadAll(io.LimitReader(reader, MaxEventBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxEventBytes {
		return nil, errors.New("learning input exceeds 1 MiB")
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return nil, errors.New("learning event required")
	}
	var events []Event
	if data[0] == '[' {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&events); err != nil {
			return nil, err
		}
		var extra any
		if err := decoder.Decode(&extra); err != io.EOF {
			return nil, errors.New("trailing learning input")
		}
	} else {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		for {
			var event Event
			err := decoder.Decode(&event)
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, err
			}
			events = append(events, event)
			if len(events) > MaxEvents {
				return nil, errors.New("too many learning events")
			}
		}
	}
	if len(events) == 0 || len(events) > MaxEvents {
		return nil, errors.New("learning stream requires 1 to 200 events")
	}
	results := make([]Result, 0, len(events))
	for _, event := range events {
		result, err := engine.Ingest(ctx, event)
		if err != nil {
			return results, err
		}
		results = append(results, result)
	}
	return results, nil
}

func (engine *Engine) Ingest(ctx context.Context, event Event) (Result, error) {
	if !engine.config.Enabled {
		return Result{Action: "disabled", Reason: "automatic learning is disabled"}, nil
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if event.Version != 0 && event.Version != 1 {
		return Result{}, errors.New("unsupported learning event version")
	}
	switch event.Kind {
	case "correction", "tool_result", "feedback", "handoff", "query", "lesson":
	default:
		return Result{}, fmt.Errorf("unknown learning event kind %q", event.Kind)
	}
	if event.Project != "" && Scope(event.Project) != engine.scope {
		return Result{Action: "rejected", Reason: "project scope mismatch"}, nil
	}
	for _, field := range []string{event.Session, event.Agent, event.Origin, event.Topic, event.Query, event.Command, event.Summary, event.Outcome, event.Cause, event.Fix, event.Target, event.Rating, event.Supersedes} {
		if err := validateText(field); err != nil {
			return Result{Action: "rejected", Reason: err.Error()}, nil
		}
	}
	if len(event.Evidence) > 8 {
		return Result{Action: "rejected", Reason: "at most eight evidence anchors are retained"}, nil
	}
	if event.Timestamp != "" {
		if _, err := time.Parse(time.RFC3339, event.Timestamp); err != nil {
			return Result{}, errors.New("invalid learning event timestamp")
		}
	}
	topic := event.Topic
	if topic == "" {
		topic = event.Command
	}
	if topic == "" {
		topic = event.Query
	}
	if topic == "" {
		topic = event.Summary
	}
	if strings.TrimSpace(topic) == "" && event.Target == "" {
		return Result{Action: "ignored", Reason: "no durable topic supplied"}, nil
	}
	if event.Kind == "query" && len(event.Evidence) == 0 {
		return Result{Action: "ignored", Reason: "navigation observations require source evidence"}, nil
	}
	id := engine.id(topic)
	if event.Target != "" {
		if !validID(event.Target) {
			return Result{Action: "rejected", Reason: "invalid learned record ID"}, nil
		}
		id = event.Target
	}
	if event.Supersedes != "" && !validID(event.Supersedes) {
		return Result{Action: "rejected", Reason: "invalid superseded record ID"}, nil
	}
	path := "learned/" + id + ".md"
	database, err := store.OpenContext(ctx, engine.options.DatabasePath)
	if err != nil {
		return Result{}, err
	}
	defer database.Close()
	var result Result
	var expiredIDs []string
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
		if len(records) >= engine.config.MaxRecords {
			records, expiredIDs, err = reclaimExpired(root, records, engine.options.Now())
			if err != nil {
				return err
			}
		}
		var previous *Record
		for i := range records {
			if records[i].ID == id {
				copy := records[i]
				previous = &copy
				break
			}
		}
		if event.Target != "" && previous == nil {
			result = Result{Action: "rejected", Reason: "learned record is not in this project"}
			return nil
		}
		if event.Kind == "feedback" && previous == nil {
			result = Result{Action: "rejected", Reason: "feedback requires an existing learned target"}
			return nil
		}
		if event.Kind == "query" && previous != nil && (previous.Status == "contested" || previous.Status == "superseded") {
			result = Result{Action: "ignored", ID: id, Reason: "retired navigation requires explicit corrected evidence or feedback"}
			return nil
		}
		if previous == nil {
			if _, statErr := root.Stat(path); statErr == nil {
				result = Result{Action: "rejected", Reason: "target path is not owned automatic knowledge"}
				return nil
			} else if !os.IsNotExist(statErr) {
				return statErr
			}
		}
		if event.Kind == "tool_result" && event.Outcome == "success" && event.ExitCode == 0 && previous == nil && event.Cause == "" && event.Fix == "" {
			result = Result{Action: "ignored", Reason: "routine successes are not durable lessons"}
			return nil
		}
		if event.Supersedes != "" {
			found := false
			for _, r := range records {
				if r.ID == event.Supersedes && r.Scope == engine.scope && r.ID != id {
					found = true
				}
			}
			if !found {
				result = Result{Action: "rejected", Reason: "superseded record is not in this project"}
				return nil
			}
		}
		if previous == nil && len(records) >= engine.config.MaxRecords {
			result = Result{Action: "suppressed", Reason: "learning record limit reached; consolidate or forget old records"}
			return nil
		}
		now := engine.options.Now().UTC()
		encoded, _ := json.Marshal(event)
		eventDigest := digest(string(encoded))
		if previous != nil && previous.LastEvent == eventDigest {
			result = Result{Action: "duplicate", ID: id, Path: path, Status: previous.Status, Trust: previous.Trust}
			return nil
		}
		record := Record{ID: id, Topic: topic, Kind: event.Kind, Scope: engine.scope, Session: event.Session, Summary: event.Summary, Content: event.Summary, Status: "provisional", Trust: "agent-suggestion", CreatedAt: now.Format(time.RFC3339), UpdatedAt: now.Format(time.RFC3339), ExpiresAt: now.AddDate(0, 0, engine.config.RetentionDays).Format(time.RFC3339), Observations: 1, LastEvent: eventDigest, Path: path, Supersedes: event.Supersedes}
		if previous != nil {
			record.CreatedAt = previous.CreatedAt
			record.Observations = previous.Observations + 1
			record.LastFailure = previous.LastFailure
			if record.Summary == "" {
				record.Summary = previous.Summary
				record.Content = previous.Content
			}
			if record.Topic == "" {
				record.Topic = previous.Topic
			}
			if record.Supersedes == "" {
				record.Supersedes = previous.Supersedes
			}
		}
		if previous != nil {
			record.Helpful = previous.Helpful
		}
		if event.Kind == "feedback" && previous != nil {
			record.Kind = previous.Kind
			record.Session = previous.Session
			record.ExpiresAt = previous.ExpiresAt
			if event.Rating == "helpful" {
				record.Helpful++
			}
		}
		if event.Origin == "user" {
			record.Trust = "user-reported"
		}
		if event.Kind == "tool_result" {
			record.Trust = "tool-observed"
		}
		anchors, allCurrent, err := engine.checkEvidence(event.Evidence)
		if err != nil {
			result = Result{Action: "rejected", Reason: err.Error()}
			return nil
		}
		record.Evidence = anchors
		if event.Kind == "feedback" && previous != nil && len(event.Evidence) == 0 {
			record.Evidence = previous.Evidence
		}
		if event.Kind == "query" {
			record.Status = "observed"
			if previous != nil && !sameEvidence(previous.Evidence, anchors) {
				record.Observations = 1
			}
			record.Summary = "Navigation recipe: " + event.Query
			record.Content = "Source locations observed for this query. This is navigation evidence, not a claim about runtime correctness."
			if allCurrent {
				record.Trust = "source-verified"
				if record.Observations >= engine.config.QueryThreshold {
					record.Status = "verified"
				} else {
					record.Status = "observed"
				}
			}
		}
		if event.Kind == "tool_result" {
			if event.Outcome == "failure" || event.ExitCode != 0 {
				record.LastFailure = event.Summary
				if record.LastFailure == "" {
					record.LastFailure = "Command reported failure: " + event.Command
				}
				record.Content = record.LastFailure
			}
			if event.Outcome == "success" && event.ExitCode == 0 {
				record.Content = "Command reported success: " + event.Command
				if record.LastFailure != "" {
					record.Content = "Earlier observation: " + record.LastFailure + "\n\nLater observation: " + record.Content + "\n\nThe sequence is observed; causality is not inferred."
				}
			}
		}
		if event.Cause != "" {
			record.Content += "\n\nReported cause: " + event.Cause
		}
		if event.Fix != "" {
			record.Content += "\n\nReported remedy: " + event.Fix
		}
		if event.Kind == "feedback" {
			switch event.Rating {
			case "wrong", "outdated":
				record.Status = "contested"
				record.Trust = "user-reported"
			case "helpful":
				if previous != nil {
					record.Status = previous.Status
					record.Trust = previous.Trust
				}
			case "confirmed":
				if allCurrent && len(anchors) > 0 {
					record.Status = "verified"
					record.Trust = "source-verified"
				} else {
					record.Trust = "user-reported"
				}
			default:
				return errors.New("feedback rating must be helpful, confirmed, wrong, or outdated")
			}
		}
		if event.Kind == "handoff" {
			record.ExpiresAt = now.Add(7 * 24 * time.Hour).Format(time.RFC3339)
		}
		if record.Summary == "" {
			record.Summary = record.Topic
		}
		if len(record.Content) > maxSummaryBytes {
			return errors.New("combined learning content exceeds 4096 bytes")
		}
		if event.Supersedes != "" {
			for _, old := range records {
				if old.ID == event.Supersedes {
					old.Status = "superseded"
					old.UpdatedAt = now.Format(time.RFC3339)
					if err := engine.writeRecord(repo, old); err != nil {
						return err
					}
				}
			}
		}
		if err := engine.writeRecord(repo, record); err != nil {
			return err
		}
		action := "created"
		if previous != nil {
			action = "updated"
		}
		result = Result{Action: action, ID: id, Path: path, Status: record.Status, Trust: record.Trust}
		return nil
	})
	if err == nil && len(expiredIDs) > 0 {
		err = database.PurgeKnowledgeConcepts(ctx, expiredIDs)
	}
	if err == nil && (result.Action == "created" || result.Action == "updated") && engine.options.OnChange != nil {
		engine.options.OnChange([]string{path})
	}
	return result, err
}

func (engine *Engine) checkEvidence(evidence []Evidence) ([]Evidence, bool, error) {
	root, err := os.OpenRoot(engine.options.SourceRoot)
	if err != nil {
		return nil, false, err
	}
	defer root.Close()
	out := make([]Evidence, 0, len(evidence))
	current := len(evidence) > 0
	for _, e := range evidence {
		if err := validateText(e.Path); err != nil {
			return nil, false, err
		}
		if err := validateText(e.Symbol); err != nil {
			return nil, false, err
		}
		if e.ContentHash != "" {
			if !strings.HasPrefix(e.ContentHash, "sha256:") || len(e.ContentHash) != 71 {
				return nil, false, errors.New("invalid evidence content hash")
			}
			if _, err := hex.DecodeString(strings.TrimPrefix(e.ContentHash, "sha256:")); err != nil {
				return nil, false, errors.New("invalid evidence content hash")
			}
		}
		if filepath.IsAbs(e.Path) {
			rel, err := filepath.Rel(engine.options.SourceRoot, e.Path)
			if err != nil {
				return nil, false, err
			}
			e.Path = rel
		}
		e.Path = filepath.ToSlash(filepath.Clean(e.Path))
		if e.Path == "." || e.Path == ".." || strings.HasPrefix(e.Path, "../") || filepath.IsAbs(e.Path) {
			return nil, false, errors.New("evidence escapes project")
		}
		file, err := boundedio.OpenRegular(root, e.Path)
		if err != nil {
			return nil, false, fmt.Errorf("evidence is not readable: %w", err)
		}
		data, err := io.ReadAll(io.LimitReader(file, (2<<20)+1))
		file.Close()
		if err != nil {
			return nil, false, err
		}
		if len(data) > 2<<20 {
			return nil, false, errors.New("evidence file exceeds 2 MiB")
		}
		if e.Symbol != "" {
			start, end, ok := engine.options.Resolve(e.Path, data, e.Symbol)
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
			return nil, false, err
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

func (engine *Engine) writeRecord(repo *knowledge.Repository, record Record) error {
	encoded, err := json.Marshal(record)
	if err != nil {
		return err
	}
	var metadata map[string]any
	if err := json.Unmarshal(encoded, &metadata); err != nil {
		return err
	}
	anchors := make([]map[string]any, 0, len(record.Evidence))
	for _, e := range record.Evidence {
		anchors = append(anchors, map[string]any{"path": e.Path, "line_start": e.LineStart, "line_end": e.LineEnd, "content_hash": e.ContentHash, "symbol": e.Symbol})
	}
	confidence := "unverified"
	if record.Status == "verified" {
		confidence = "verified"
	}
	header := map[string]any{"type": "Playbook", "title": record.Summary, "description": record.Summary, "tags": []string{"automatic", record.Kind}, "timestamp": record.UpdatedAt, "prowl": map[string]any{"id": record.ID, "status": record.Status, "confidence": confidence, "source": "automatic", "anchors": anchors, "automatic": metadata}}
	frontmatter, err := yaml.Marshal(header)
	if err != nil {
		return err
	}
	doc, err := (okfv01.Codec{}).Parse(record.Path, append(append([]byte("---\n"), frontmatter...), []byte("---\n\n"+record.Content+"\n")...))
	if err != nil {
		return err
	}
	return repo.Write(doc)
}

func AutomaticRecord(doc *knowledge.Document) (Record, bool) {
	if doc == nil || doc.Prowl.Source != "automatic" || doc.Frontmatter == nil {
		return Record{}, false
	}
	var header map[string]any
	if err := doc.Frontmatter.Decode(&header); err != nil {
		return Record{}, false
	}
	prowl, ok := header["prowl"].(map[string]any)
	if !ok {
		return Record{}, false
	}
	encoded, err := json.Marshal(prowl["automatic"])
	if err != nil {
		return Record{}, false
	}
	var record Record
	if json.Unmarshal(encoded, &record) != nil || !validID(record.ID) {
		return Record{}, false
	}
	return record, true
}

func (engine *Engine) records(repo *knowledge.Repository) ([]Record, error) {
	docs, err := repo.List()
	if err != nil {
		return nil, err
	}
	out := make([]Record, 0)
	for _, doc := range docs {
		record, ok := AutomaticRecord(doc)
		if !ok || record.Scope != engine.scope || filepath.ToSlash(doc.Path) != "learned/"+record.ID+".md" {
			continue
		}
		record.Path = filepath.ToSlash(doc.Path)
		out = append(out, record)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (engine *Engine) ObserveQuery(ctx context.Context, session, query string, evidence []Evidence) (Result, error) {
	return engine.Ingest(ctx, Event{Version: 1, Kind: "query", Session: session, Origin: "tool", Topic: "query:" + normalized(query), Query: query, Outcome: "success", Evidence: evidence, Timestamp: engine.options.Now().UTC().Format(time.RFC3339Nano)})
}

func (engine *Engine) Enabled() bool { return engine.config.Enabled }
