package application

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/neur0map/prowl/internal/netpolicy"
	"github.com/neur0map/prowl/internal/remotegit"
	"github.com/neur0map/prowl/internal/research"
)

func remoteFixture(t *testing.T, files map[string]string) (string, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("local Git transport requires git")
	}
	root := t.TempDir()
	for _, dir := range []string{"objects", "refs/heads"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(kind string, data []byte) []byte {
		payload := append([]byte(fmt.Sprintf("%s %d\x00", kind, len(data))), data...)
		hash := sha1.Sum(payload)
		name := hex.EncodeToString(hash[:])
		if err := os.MkdirAll(filepath.Join(root, "objects", name[:2]), 0700); err != nil {
			t.Fatal(err)
		}
		var compressed bytes.Buffer
		writer := zlib.NewWriter(&compressed)
		if _, err := writer.Write(payload); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "objects", name[:2], name[2:]), compressed.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		return hash[:]
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	var tree []byte
	for _, name := range names {
		oid := write("blob", []byte(files[name]))
		tree = append(tree, []byte("100644 "+name+"\x00")...)
		tree = append(tree, oid...)
	}
	treeID := hex.EncodeToString(write("tree", tree))
	commit := "tree " + treeID + "\nauthor Fixture <fixture@example.test> 1 +0000\ncommitter Fixture <fixture@example.test> 1 +0000\n\nfixture\n"
	commitID := hex.EncodeToString(write("commit", []byte(commit)))
	for name, data := range map[string]string{
		"HEAD":            "ref: refs/heads/main\n",
		"refs/heads/main": commitID + "\n",
		"config":          "[core]\nrepositoryformatversion = 0\nbare = true\n[uploadpack]\nallowFilter = true\nallowAnySHA1InWant = true\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root, commitID
}

func remoteTestState(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	isolateApplicationBrain(t)
	t.Setenv("PROWL_LEARNING", "on")
	return zeroInitSource(t)
}

func TestRemoteReadRangeHashAndScopedRecovery(t *testing.T) {
	start := remoteTestState(t)
	raw := "package sample\r\n\r\nfunc Lantern() int { return 7 }\r\n"
	repository, commit := remoteFixture(t, map[string]string{"sample.go": raw})
	hash := sha256.Sum256([]byte(raw))
	ctx := WithSession(context.Background(), "exact-session")
	value, err := ExploreRemote(ctx, start, ExploreRequest{Operation: "read", URL: repository, Transport: "local", Ref: commit, Paths: []string{"sample.go"}, StartLine: 3, EndLine: 3, Hash: hex.EncodeToString(hash[:])})
	if err != nil {
		t.Fatal(err)
	}
	result := value.(ExploreResult)
	reads := result.Data.([]RemoteRead)
	if len(reads) != 1 || reads[0].Text != "func Lantern() int { return 7 }\r\n" || reads[0].Source.Revision != commit || reads[0].Source.SHA256 != hex.EncodeToString(hash[:]) {
		t.Fatalf("bad exact range: %+v", reads)
	}
	if result.Cost.BlobBytes != int64(len(raw)) || result.Cost.WireBytes == 0 {
		t.Fatalf("whole blob cost missing: %+v", result.Cost)
	}
	if result.Retention.Status != "retained" || len(result.Retention.Records) != 1 {
		t.Fatalf("retention: %+v", result.Retention)
	}
	store, access, err := OpenResearch(ctx, start, netpolicy.Policy{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	record := result.Retention.Records[0]
	window, err := store.Recover(ctx, research.WindowRequest{Access: access, ID: record.ID, Representation: "raw", Hash: record.RawHash, Limit: len(raw)})
	if err != nil || string(window.Data) != raw {
		t.Fatalf("exact recovery failed: %q %v", window.Data, err)
	}
	_, err = store.Get(WithSession(context.Background(), "other"), research.GetRequest{Access: research.Access{Owner: access.Owner, SessionID: "other"}, ID: record.ID})
	if err == nil {
		t.Fatal("other session recovered retained source")
	}
	_, err = ExploreRemote(ctx, start, ExploreRequest{Operation: "read", URL: repository, Transport: "local", Ref: commit, Path: "sample.go", Hash: strings.Repeat("0", 64), NoRetain: true})
	if err == nil {
		t.Fatal("mismatched source hash accepted")
	}
}

func TestRemotePortableContinuationAndNoRetain(t *testing.T) {
	start := remoteTestState(t)
	repository, commit := remoteFixture(t, map[string]string{"a.go": "package a\n", "b.go": "package b\n", "c.go": "package c\n"})
	request := ExploreRequest{Operation: "tree", URL: repository, Transport: "local", Ref: commit, Limit: 1}
	first, err := ExploreRemote(context.Background(), start, request)
	if err != nil {
		t.Fatal(err)
	}
	page := first.(ExploreResult)
	if page.Coverage.Next == "" {
		t.Fatalf("missing portable continuation: %+v", page)
	}
	request.Next = page.Coverage.Next
	second, err := ExploreRemote(context.Background(), start, request)
	if err != nil {
		t.Fatal(err)
	}
	next := second.(ExploreResult)
	if next.Error != "" || next.Data.([]remotegit.Entry)[0].Path == page.Data.([]remotegit.Entry)[0].Path {
		t.Fatalf("continuation did not advance: %+v", next)
	}
	request.Next, request.NoRetain = "", true
	ephemeral, err := ExploreRemote(context.Background(), start, request)
	if err != nil {
		t.Fatal(err)
	}
	transient := ephemeral.(ExploreResult)
	if transient.Coverage.Next != "" || transient.Coverage.Complete || !strings.Contains(transient.Coverage.Reason, "continuation-unavailable") {
		t.Fatalf("unusable ephemeral continuation issued: %+v", transient.Coverage)
	}
}

func TestRemoteIndexActualCountsAndSelectedCoverage(t *testing.T) {
	start := remoteTestState(t)
	repository, commit := remoteFixture(t, map[string]string{"widget.go": "package widget\nfunc Lantern() int { return 7 }\n", "unparsed.xyz": "not a supported language\n"})
	request := ExploreRequest{Operation: "index", URL: repository, Transport: "local", Ref: commit, Full: true, NoRetain: true}
	value, err := ExploreRemote(context.Background(), start, request)
	if err != nil {
		t.Fatal(err)
	}
	result := value.(ExploreResult)
	indexed := result.Data.(RemoteIndex)
	if result.Error != "" || indexed.Materialized != 2 || indexed.Indexed != 1 || indexed.Symbols == 0 || indexed.CompleteGraph || indexed.Coverage.Complete {
		t.Fatalf("manufactured full graph: %+v, %s", indexed, result.Error)
	}
	request.Full, request.Paths, request.Question = false, []string{"widget.go"}, "Lantern"
	value, err = ExploreRemote(context.Background(), start, request)
	if err != nil {
		t.Fatal(err)
	}
	selected := value.(ExploreResult).Data.(RemoteIndex)
	if selected.Indexed != 1 || selected.CompleteGraph || selected.Coverage.Complete || selected.Context == nil || len(selected.Context.Items) == 0 {
		t.Fatalf("selected indexing: %+v", selected)
	}
	for _, item := range selected.Context.Items {
		for _, citation := range item.Citations {
			if !strings.Contains(citation.URI, commit) {
				t.Fatalf("scratch citation escaped: %+v", citation)
			}
		}
	}
}

func TestRemoteSemanticContextWithoutLiteralSourceMatch(t *testing.T) {
	start := remoteTestState(t)
	repository, commit := remoteFixture(t, map[string]string{
		"persist.go": "package fixture\nfunc SaveUser(u User) error { return db.Insert(u) }\n",
		"web.go":     "package fixture\nfunc HandleRequest(w http.ResponseWriter, r *http.Request) { renderTemplate(w) }\n",
	})
	question := "store a record in the database table"
	value, err := ExploreRemote(context.Background(), start, ExploreRequest{Operation: "index", URL: repository, Transport: "local", Ref: commit, Full: true, Question: question, NoRetain: true})
	if err != nil {
		t.Fatal(err)
	}
	result := value.(ExploreResult)
	indexed := result.Data.(RemoteIndex)
	if result.Error != "" || !indexed.Semantic.Complete || indexed.Semantic.EmbeddedChunks < 2 || indexed.Semantic.EmbeddedInputs < 2 || indexed.Semantic.InputBytes == 0 || indexed.Semantic.QueryInputs != 1 || indexed.Semantic.QueryBytes != int64(len(question)) || indexed.Context == nil {
		t.Fatalf("semantic build/query not performed: %+v, %s", indexed, result.Error)
	}
	matched := false
	for _, item := range indexed.Context.Items {
		for _, citation := range item.Citations {
			if citation.Path == "persist.go" && strings.Contains(strings.Join(item.WhySelected, " "), "semantic") {
				matched = true
			}
		}
	}
	if !matched {
		t.Fatalf("database persistence was not recovered semantically: %+v", indexed.Context.Items)
	}
}

func TestRemoteSemanticChunkCapReportsIncomplete(t *testing.T) {
	start := remoteTestState(t)
	repository, commit := remoteFixture(t, map[string]string{
		"a.go": "package fixture\nfunc First() int { return 1 }\n",
		"b.go": "package fixture\nfunc Second() int { return 2 }\n",
	})
	value, err := ExploreRemote(context.Background(), start, ExploreRequest{Operation: "index", URL: repository, Transport: "local", Ref: commit, Full: true, Limit: 1, NoRetain: true})
	if err != nil {
		t.Fatal(err)
	}
	result := value.(ExploreResult)
	indexed := result.Data.(RemoteIndex)
	if result.Error != "" || indexed.Semantic.EmbeddedChunks != 1 || indexed.Semantic.RemainingChunks == 0 || indexed.Semantic.Complete || indexed.CompleteGraph || result.Coverage.Complete || !strings.Contains(result.Coverage.Reason, "semantic-chunk-limit") {
		t.Fatalf("capped vectors claimed complete: %+v, coverage=%+v", indexed, result.Coverage)
	}
}

func TestRemoteNoRetainDoesNotInitializeOwnerState(t *testing.T) {
	remoteTestState(t)
	home := filepath.Join(t.TempDir(), "absent-brain")
	t.Setenv("PROWL_BRAIN_HOME", home)
	t.Setenv("PROWL_GIT_AUTHORIZATION", "must-not-be-used-implicitly")
	t.Setenv("PROWL_LEARNING", "off")
	repository, commit := remoteFixture(t, map[string]string{"sample.go": "package sample\nfunc Lantern() int { return 7 }\n"})
	value, err := ExploreRemote(WithRoot(context.Background(), t.TempDir()), ".", ExploreRequest{Operation: "read", URL: repository, Transport: "local", Ref: commit, Path: "sample.go", NoRetain: true})
	if err != nil {
		t.Fatal(err)
	}
	result := value.(ExploreResult)
	if result.Error != "" || result.Retention.Status != "not-requested" {
		t.Fatalf("explicit ephemeral read failed: %+v", result)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("ephemeral read initialized persistent state: %v", err)
	}
}

func TestRemoteLineRangesPreserveExactTerminators(t *testing.T) {
	blob := remotegit.Blob{Entry: remotegit.Entry{Path: "source.go"}, Data: []byte("one\r\ntwo\nthree"), Bytes: 14}
	for _, test := range []struct {
		start, end int
		text       string
		last       int
	}{
		{0, 0, "one\r\ntwo\nthree", 3},
		{2, 2, "two\n", 2},
		{3, 0, "three", 3},
		{4, 0, "", 0},
	} {
		result := remoteRead(blob, test.start, test.end)
		if result.Text != test.text || result.EndLine != test.last {
			t.Fatalf("range %d-%d: %+v", test.start, test.end, result)
		}
	}
}

func TestRemoteContinuationKeyConcurrentAndPrivate(t *testing.T) {
	remoteTestState(t)
	var wg sync.WaitGroup
	keys := make([][]byte, 8)
	failures := make([]error, len(keys))
	for i := range keys {
		wg.Go(func() { keys[i], failures[i] = remoteContinuationKey("owner/session") })
	}
	wg.Wait()
	for i := range keys {
		if failures[i] != nil || !bytes.Equal(keys[0], keys[i]) {
			t.Fatalf("key publication race: %v", failures)
		}
	}
	other, err := remoteContinuationKey("owner/other-session")
	if err != nil || bytes.Equal(keys[0], other) {
		t.Fatal("private keys crossed owner/session domains")
	}
}
