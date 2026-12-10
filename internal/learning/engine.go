package learning

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/knowledge/okfv01"
	"github.com/neur0map/prowl/internal/parse/extract"
	"github.com/neur0map/prowl/internal/redact"
	"github.com/neur0map/prowl/internal/store"
	"github.com/neur0map/prowl/internal/workspace"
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

// ForWorkspace is a compatibility local engine; managed transports use Catalog.
func ForWorkspace(ws *workspace.Workspace) (*Engine, error) {
	return New(Options{SourceRoot: ws.Root, KnowledgeRoot: ws.Knowledge, ConfigPath: filepath.Join(ws.Path, "learning.toml"), DatabasePath: ws.DB, Resolve: extract.SymbolRange, Scope: StableScope(ws.ProjectID, ws.WorktreeID), LegacyScopes: ws.LegacyScopes})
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
	config, err := LoadConfigContext(context.Background(), options.ConfigPath)
	if err != nil {
		return nil, err
	}
	if options.Scope == "" {
		options.Scope = Scope(root)
	}
	return &Engine{options: options, config: config, scope: options.Scope}, nil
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
	return RecordID(engine.scope, topic, "")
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
			return nil, errors.New("invalid learning JSON input")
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
				return nil, errors.New("invalid learning JSON input")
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
	now := engine.options.Now().UTC()
	prepared, result, err := Prepare(ctx, event, PrepareOptions{SourceRoot: engine.options.SourceRoot, Resolve: engine.options.Resolve, Now: now})
	if err != nil || result.Action != "prepared" {
		return result, err
	}
	event = prepared.Event
	session := ""
	if event.Kind == "handoff" {
		session = event.Session
	}
	id := RecordID(engine.scope, prepared.TopicKey, session)
	if event.Target != "" {
		id = event.Target
	}
	database, err := store.OpenContext(ctx, engine.options.DatabasePath)
	if err != nil {
		return Result{}, err
	}
	defer database.Close()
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
			records, expiredIDs, err = reclaimExpired(root, records, now)
			if err != nil {
				return err
			}
		}
		var previous, superseded *Record
		for i := range records {
			if records[i].ID == id {
				previous = &records[i]
				break
			}
		}
		// Stable-scope cutover keeps imported IDs: aliases never create a
		// renamed duplicate recipe on the next observation.
		if previous == nil && event.Target == "" {
			for i := range records {
				if normalized(records[i].Topic) == prepared.TopicKey && (records[i].Kind != "handoff" && event.Kind != "handoff" || records[i].Kind == "handoff" && event.Kind == "handoff" && records[i].Session == event.Session) {
					previous = &records[i]
					id = previous.ID
					break
				}
			}
		}
		if event.Supersedes != "" {
			for i := range records {
				if records[i].ID == event.Supersedes {
					copy := records[i]
					copy.Scope = engine.scope
					superseded = &copy
					break
				}
			}
		}
		if previous == nil {
			if _, statErr := root.Stat("learned/" + id + ".md"); statErr == nil {
				result = Result{Action: "rejected", Reason: "target path is not owned automatic knowledge"}
				return nil
			} else if !os.IsNotExist(statErr) {
				return statErr
			}
		}
		folded, err := Fold(ctx, FoldInput{Prepared: prepared, ID: id, Scope: engine.scope, Previous: previous, Superseded: superseded, Config: engine.config, Now: now})
		if err != nil {
			return err
		}
		result = folded.Result
		if result.Action == "created" && len(records) >= engine.config.MaxRecords {
			result = Result{Action: "suppressed", Reason: "learning record limit reached; consolidate or forget old records"}
			return nil
		}
		for _, record := range folded.Records {
			if err := engine.writeRecord(repo, record); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil && len(expiredIDs) > 0 {
		err = database.PurgeKnowledgeConcepts(ctx, expiredIDs)
	}
	if err == nil && (result.Action == "created" || result.Action == "updated") && engine.options.OnChange != nil {
		engine.options.OnChange([]string{result.Path})
	}
	return result, err
}

func (engine *Engine) writeRecord(repo *knowledge.Repository, record Record) error {
	doc, err := RecordDocument(record)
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
	scopes := append([]string{engine.scope}, engine.options.LegacyScopes...)
	for _, doc := range docs {
		record, ok := DecodeAutomaticDocument(doc, scopes)
		if !ok {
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
