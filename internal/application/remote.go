package application

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/neur0map/prowl/internal/evidence"
	"github.com/neur0map/prowl/internal/netpolicy"
	"github.com/neur0map/prowl/internal/remotegit"
	"github.com/neur0map/prowl/internal/research"
)

// ExploreRequest selects an explicit immutable remote-source operation.
// Authorization is host supplied only; it is never decoded from tool input.
type ExploreRequest struct {
	Operation     string   `json:"operation"`
	URL           string   `json:"url"`
	Ref           string   `json:"ref,omitempty"`
	Transport     string   `json:"transport,omitempty"`
	Path          string   `json:"path,omitempty"`
	Paths         []string `json:"paths,omitempty"`
	Pattern       string   `json:"pattern,omitempty"`
	Query         string   `json:"query,omitempty"`
	Next          string   `json:"next,omitempty"`
	Prefix        string   `json:"prefix,omitempty"`
	Question      string   `json:"question,omitempty"`
	Hash          string   `json:"hash,omitempty"`
	Recursive     bool     `json:"recursive,omitempty"`
	Regex         bool     `json:"regex,omitempty"`
	IgnoreCase    bool     `json:"ignore_case,omitempty"`
	Full          bool     `json:"full,omitempty"`
	NoRetain      bool     `json:"no_retain,omitempty"`
	Limit         int      `json:"limit,omitempty"`
	StartLine     int      `json:"start_line,omitempty"`
	EndLine       int      `json:"end_line,omitempty"`
	BudgetTokens  int      `json:"budget_tokens,omitempty"`
	Authorization string   `json:"-"`
	MaxWireBytes  int64    `json:"max_wire_bytes,omitempty"`
}

type RemoteRetention struct {
	Status  string            `json:"status"`
	Records []research.Record `json:"records,omitempty"`
}

type ExploreResult struct {
	remotegit.Result
	Operation string          `json:"operation"`
	Data      any             `json:"data,omitempty"`
	Retention RemoteRetention `json:"retention"`
	Error     string          `json:"error,omitempty"`
}

type RemoteRead struct {
	Path      string          `json:"path"`
	OID       string          `json:"oid"`
	Source    evidence.Source `json:"source"`
	Text      string          `json:"text,omitempty"`
	Bytes     int64           `json:"bytes"`
	StartLine int             `json:"start_line,omitempty"`
	EndLine   int             `json:"end_line,omitempty"`
	Flags     []string        `json:"flags,omitempty"`
}

// ExploreRemote does not open a source project or load models except for the
// explicitly requested scratch index. All downloaded objects are ephemeral.
func ExploreRemote(ctx context.Context, start string, req ExploreRequest) (any, error) {
	ctx = WithSession(ctx, SessionID(ctx))
	switch req.Operation {
	case "open", "tree", "find", "read", "search", "refs", "log", "index":
	default:
		return nil, errors.New("unknown remote exploration operation")
	}
	if req.URL == "" {
		return nil, errors.New("remote repository URL is required")
	}
	if req.Path != "" && len(req.Paths) > 0 {
		return nil, errors.New("select path or paths, not both")
	}
	if req.Limit < 0 || req.BudgetTokens < 0 || req.MaxWireBytes < 0 {
		return nil, errors.New("remote limits must not be negative")
	}
	if req.Operation == "index" && req.Limit > 4096 {
		return nil, errors.New("index chunk limit must be between 1 and 4096")
	}
	if req.StartLine < 0 || req.EndLine < 0 || (req.EndLine > 0 && req.EndLine < req.StartLine) {
		return nil, errors.New("invalid line range")
	}
	if req.Hash != "" && (req.Operation != "read" || len(remotePaths(req)) != 1 || !validRemoteHash(req.Hash)) {
		return nil, errors.New("hash verification requires one read path and a full SHA-256")
	}
	if req.Operation == "read" && len(remotePaths(req)) == 0 {
		return nil, errors.New("read requires explicit paths")
	}
	if req.Operation == "index" && (req.Full == (len(remotePaths(req)) > 0)) {
		return nil, errors.New("index requires either explicit paths or --full")
	}
	scratch, err := os.MkdirTemp("", "prowl-remote-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(scratch)
	cfg := remotegit.Config{URL: req.URL, Transport: remotegit.Transport(req.Transport), Authorization: req.Authorization, CacheDir: scratch, Limits: remotegit.Limits{MaxWireBytes: req.MaxWireBytes}}
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	cfg.AccessScope = hex.EncodeToString(nonce[:])
	retention := RemoteRetention{Status: "not-requested"}
	var rs *research.Store
	var access research.Access
	var ticket research.Ticket
	portable := false
	if !req.NoRetain {
		retention.Status = "disabled-or-unavailable"
		rs, access, err = OpenResearch(ctx, start, netpolicy.Policy{})
		if err == nil {
			defer rs.Close()
			ticket, err = rs.Begin(ctx, access) // Capture before any remote work.
			if err == nil {
				cfg.AccessScope = access.Owner.ProjectID + "\x00" + access.Owner.WorktreeID + "\x00" + access.SessionID
				cfg.ContinuationKey, err = remoteContinuationKey(cfg.AccessScope)
				portable = err == nil
				retention.Status = "ready"
			} else {
				rs = nil
			}
		}
	}
	if !portable && req.Next != "" {
		return nil, errors.New("continuation requires available owner/session retention and its private key")
	}
	client, err := remotegit.New(cfg)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	out := ExploreResult{Operation: req.Operation, Retention: retention}
	var blobs []remotegit.Blob
	if req.Operation == "refs" {
		result, opErr := client.Refs(ctx, remotegit.RefsRequest{Prefix: req.Prefix, Limit: req.Limit, Next: req.Next})
		out.Result, out.Data, err = result.Result, result.Refs, opErr
	} else {
		repo, opened, openErr := client.Open(ctx, remotegit.OpenRequest{Ref: req.Ref})
		if openErr != nil {
			return nil, openErr
		}
		out.Result = opened.Result
		switch req.Operation {
		case "open":
		case "tree":
			result, opErr := repo.List(ctx, remotegit.ListRequest{Path: req.Path, Recursive: req.Recursive, Limit: req.Limit, Next: req.Next})
			out.Result, out.Data, err = result.Result, result.Entries, opErr
		case "find":
			result, opErr := repo.Find(ctx, remotegit.FindRequest{Path: req.Path, Pattern: req.Pattern, Limit: req.Limit, Next: req.Next})
			out.Result, out.Data, err = result.Result, result.Entries, opErr
		case "search":
			result, opErr := repo.Search(ctx, remotegit.SearchRequest{Path: req.Path, Query: req.Query, Regex: req.Regex, IgnoreCase: req.IgnoreCase, Limit: req.Limit, Next: req.Next})
			out.Result, out.Data, err = result.Result, result.Matches, opErr
		case "log":
			result, opErr := repo.Log(ctx, remotegit.LogRequest{Limit: req.Limit, Next: req.Next})
			out.Result, out.Data, err = result.Result, result.Commits, opErr
		case "read":
			result, opErr := repo.ReadBatch(ctx, remotegit.ReadBatchRequest{Paths: remotePaths(req), Next: req.Next})
			out.Result, blobs, err = result.Result, result.Blobs, opErr
			reads := make([]RemoteRead, 0, len(blobs))
			for _, blob := range blobs {
				if req.Hash != "" && blob.Source.SHA256 != strings.ToLower(req.Hash) {
					return nil, errors.New("remote blob SHA-256 mismatch")
				}
				reads = append(reads, remoteRead(blob, req.StartLine, req.EndLine))
			}
			out.Data = reads
		case "index":
			out.Result, out.Data, err = remoteIndex(ctx, repo, req, scratch)
		}
		// Opening verifies live membership and has a real wire/decompression cost.
		if req.Operation != "open" {
			addRemoteCost(&out.Cost, opened.Cost)
		}
	}
	if err != nil {
		out.Coverage.Complete = false
		if out.Coverage.Reason == "" {
			out.Coverage.Reason = "operation-error"
		}
		// Domain errors can contain remote-controlled text; do not echo it.
		out.Error = "remote operation incomplete"
	}
	if !portable && out.Coverage.Next != "" {
		out.Coverage.Next = ""
		out.Coverage.Complete = false
		out.Coverage.Reason = strings.Trim(out.Coverage.Reason+",continuation-unavailable-without-retention", ",")
	}
	if rs != nil && retention.Status == "ready" {
		out.Retention.Status = "retained"
		retain := func(source evidence.Source, raw []byte, text string) {
			if out.Retention.Status != "retained" {
				return
			}
			record, putErr := rs.Put(ctx, research.PutRequest{Access: access, Ticket: ticket, Source: source, Raw: raw, Text: text, Provenance: research.Provenance{Producer: "prowl-remote", Version: "1", RequestedURL: req.URL, FetchedURL: out.Snapshot.Repository}})
			if putErr != nil {
				out.Retention.Status = "rejected"
				return
			}
			out.Retention.Records = append(out.Retention.Records, record)
		}
		if req.Operation == "read" {
			for _, blob := range blobs {
				if blob.Kind == "file" && len(blob.Flags) == 0 {
					retain(blob.Source, blob.Data, string(blob.Data))
				}
			}
		} else {
			raw, marshalErr := json.Marshal(struct {
				Result remotegit.Result `json:"result"`
				Data   any              `json:"data,omitempty"`
			}{out.Result, out.Data})
			if marshalErr == nil {
				source := out.Source
				source.SHA256 = ""
				source.Kind = "remote-" + req.Operation
				retain(source, raw, string(raw))
			} else {
				out.Retention.Status = "rejected"
			}
		}
		if len(out.Retention.Records) == 0 && out.Retention.Status == "retained" {
			out.Retention.Status = "no-retainable-content"
		}
	}
	return out, nil
}

func remotePaths(req ExploreRequest) []string {
	if len(req.Paths) > 0 {
		return req.Paths
	}
	if req.Path != "" {
		return []string{req.Path}
	}
	return nil
}
func validRemoteHash(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == sha256.Size
}
func addRemoteCost(total *remotegit.Cost, extra remotegit.Cost) {
	total.WireBytes += extra.WireBytes
	total.DecompressedBytes += extra.DecompressedBytes
	total.Objects += extra.Objects
	total.Blobs += extra.Blobs
	total.BlobBytes += extra.BlobBytes
}
func remoteRead(blob remotegit.Blob, start, end int) RemoteRead {
	result := RemoteRead{Path: blob.Path, OID: blob.OID, Source: blob.Source, Bytes: blob.Bytes, Flags: blob.Flags}
	if len(blob.Flags) > 0 {
		return result
	}
	if start == 0 {
		start = 1
	}
	data := blob.Data
	line, begin, finish, last := 1, -1, len(data), 0
	for i := range data {
		if line == start && begin < 0 {
			begin = i
		}
		last = line
		if data[i] == '\n' {
			if end > 0 && line == end {
				finish = i + 1
				break
			}
			line++
		}
	}
	if begin < 0 {
		return result
	}
	result.Text = string(data[begin:finish])
	result.StartLine, result.EndLine = start, last
	result.Source.StartLine, result.Source.EndLine = start, last
	return result
}

var errRemoteKey = errors.New("private remote continuation key unavailable")
