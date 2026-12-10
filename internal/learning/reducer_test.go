package learning

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/knowledge/okfv01"
)

func preparedForTest(t *testing.T, root string, event Event) PreparedEvent {
	t.Helper()
	prepared, result, err := Prepare(context.Background(), event, PrepareOptions{SourceRoot: root})
	if err != nil || result.Action != "prepared" {
		t.Fatalf("prepare: result=%+v err=%v", result, err)
	}
	return prepared
}

func reducerSource(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "cache.go"), []byte("package cache\nfunc Policy() string { return \"bounded\" }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestPrepareRejectsWholePayloadBeforeRetention(t *testing.T) {
	root := reducerSource(t)
	secret := "ghp_" + strings.Repeat("A", 36)
	cases := []Event{
		{Kind: "query", Query: "private navigation", Evidence: []Evidence{{Path: "cache.go"}, {Path: "../private.go"}}},
		{Kind: "query", Query: "private navigation", Evidence: []Evidence{{Path: "cache.go"}, {Path: secret}}},
		{Kind: "lesson", Summary: "private note", Evidence: []Evidence{{Path: "cache.go", Symbol: secret}}},
		{Kind: "lesson", Summary: "private note", Evidence: []Evidence{{Path: "cache.go", ContentHash: secret}}},
		{Kind: secret, Summary: "private note"},
		{Kind: "lesson", Summary: secret},
		{Kind: "feedback", Target: RecordID("owner", "topic", ""), Rating: secret},
	}
	for i, event := range cases {
		prepared, result, err := Prepare(context.Background(), event, PrepareOptions{SourceRoot: root})
		if !reflect.DeepEqual(prepared, PreparedEvent{}) {
			t.Fatalf("case %d retained rejected payload", i)
		}
		if err == nil && result.Action != "rejected" {
			t.Fatalf("case %d accepted invalid event: %+v", i, result)
		}
		diagnostic := result.Reason
		if err != nil {
			diagnostic += err.Error()
		}
		if strings.Contains(diagnostic, secret) || strings.Contains(diagnostic, "private.go") {
			t.Fatalf("case %d leaked rejected evidence in diagnostics", i)
		}
	}
}

func TestFoldReplayUsesOriginalPreparedInputsWithoutIO(t *testing.T) {
	root := reducerSource(t)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	event := Event{Kind: "query", Query: "bounded policy", Evidence: []Evidence{{Path: "cache.go", Symbol: "Policy"}}, ProducerID: "native", Epoch: "one", EventID: "query-1"}
	prepared := preparedForTest(t, root, event)
	in := FoldInput{Prepared: prepared, ID: RecordID("owner", prepared.TopicKey, ""), Scope: "owner", Now: now}
	if err := os.Remove(filepath.Join(root, "cache.go")); err != nil {
		t.Fatal(err)
	}
	one, err := Fold(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	two, err := Fold(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(one, two) || len(one.Records) != 1 {
		t.Fatal("same accepted inputs did not replay deterministically")
	}
	before, _ := json.Marshal(one.Records[0])
	in.Previous = &one.Records[0]
	in.Now = now.Add(24 * time.Hour)
	replayed, err := Fold(context.Background(), in)
	if err != nil || replayed.Result.Action != "duplicate" || len(replayed.Records) != 0 {
		t.Fatalf("replay incremented observation: %+v %v", replayed, err)
	}
	after, _ := json.Marshal(one.Records[0])
	if string(before) != string(after) {
		t.Fatal("fold mutated previous canonical transition")
	}
	// Neither acceptance clock enters retry identity when the producer omitted ts.
	plain := Event{Kind: "lesson", Summary: "Preserve the original boundary"}
	p1, _, _ := Prepare(context.Background(), plain, PrepareOptions{Now: now})
	p2, _, _ := Prepare(context.Background(), plain, PrepareOptions{Now: now.Add(time.Hour)})
	first, err := Fold(context.Background(), FoldInput{Prepared: p1, ID: RecordID("owner", p1.TopicKey, ""), Scope: "owner", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	retry, err := Fold(context.Background(), FoldInput{Prepared: p2, ID: first.Records[0].ID, Scope: "owner", Previous: &first.Records[0], Now: now.Add(time.Hour)})
	if err != nil || retry.Result.Action != "duplicate" {
		t.Fatalf("new acceptance timestamp changed replay identity: %+v %v", retry, err)
	}
}

func TestAllObservationKindsRespectStickyRetirement(t *testing.T) {
	root := reducerSource(t)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	id := RecordID("owner", "policy", "")
	for _, status := range []string{"contested", "superseded"} {
		previous := Record{ID: id, Kind: "query", Status: status, Trust: "user-reported", Scope: "owner", Topic: "policy", Summary: "Retired advice", Observations: 3}
		events := []Event{
			{Kind: "query", Query: "policy", Evidence: []Evidence{{Path: "cache.go", Symbol: "Policy"}}},
			{Kind: "tool_result", Topic: "policy", Outcome: "success", Cause: "reported", Fix: "reported"},
			{Kind: "lesson", Topic: "policy", Summary: "Retry old advice"},
			{Kind: "correction", Origin: "user", Topic: "policy", Summary: "Origin is not authority"},
			{Kind: "handoff", Topic: "policy", Summary: "Private retry", Session: "one"},
		}
		for _, rating := range []string{"helpful", "confirmed", "wrong", "outdated"} {
			events = append(events, Event{Kind: "feedback", Origin: "agent", Target: id, Rating: rating, Evidence: []Evidence{{Path: "cache.go", Symbol: "Policy"}}})
		}
		for _, event := range events {
			prepared := preparedForTest(t, root, event)
			out, err := Fold(context.Background(), FoldInput{Prepared: prepared, ID: id, Scope: "owner", Previous: &previous, Now: now})
			if err != nil || out.Result.Action != "ignored" || len(out.Records) != 0 {
				t.Fatalf("%s revived through %s/%s: %+v %v", status, event.Kind, event.Rating, out, err)
			}
			if previous.Status != status || previous.Trust != "user-reported" {
				t.Fatal("retirement input mutated")
			}
		}
	}
}

func TestOwnerRevivalRequiresNewCurrentEvidenceForVerification(t *testing.T) {
	root := reducerSource(t)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	id := RecordID("owner", "policy", "")
	previous := Record{ID: id, Kind: "lesson", Status: "contested", Trust: "user-reported", Scope: "owner", Topic: "policy", Summary: "Retired advice", Content: "Retired advice", Observations: 2}
	for _, hash := range []string{"", "sha256:" + strings.Repeat("0", 64)} {
		prepared := preparedForTest(t, root, Event{Kind: "feedback", Origin: "user", Target: id, Rating: "confirmed", Evidence: []Evidence{{Path: "cache.go", Symbol: "Policy", ContentHash: hash}}})
		in := FoldInput{Prepared: prepared, ID: id, Scope: "owner", Previous: &previous, Now: now}
		unauthorized, err := Fold(context.Background(), in)
		if err != nil || unauthorized.Result.Action != "ignored" {
			t.Fatal("user-origin string authorized revival")
		}
		in.AllowRevival = true
		out, err := Fold(context.Background(), in)
		if err != nil || len(out.Records) != 1 {
			t.Fatalf("trusted revival: %+v %v", out, err)
		}
		if hash == "" && (out.Result.Status != "verified" || out.Result.Trust != "source-verified") {
			t.Fatal("current explicit evidence did not revive")
		}
		if hash != "" && (out.Result.Status == "verified" || out.Result.Trust == "source-verified") {
			t.Fatal("stale owner evidence invented verification")
		}
	}
}

func TestCallerAssignedIDsKeepSameTopicHandoffsSeparate(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	var private []Record
	for _, session := range []string{"one", "two"} {
		prepared := preparedForTest(t, "", Event{Kind: "handoff", Topic: "same normalized topic", Session: session, Summary: "Private work for " + session})
		// Deliberately unrelated to the topic: storage owns the opaque ID.
		id := RecordID("owner", "storage-slot-"+session, "")
		out, err := Fold(context.Background(), FoldInput{Prepared: prepared, ID: id, Scope: "owner", Now: now})
		if err != nil || len(out.Records) != 1 {
			t.Fatalf("private fold: %+v %v", out, err)
		}
		private = append(private, out.Records[0])
	}
	if private[0].ID == private[1].ID || strings.Contains(private[1].Content, "for one") {
		t.Fatal("reducer merged caller-assigned private identities")
	}
	engine, _ := fixtureEngine(t)
	ctx := context.Background()
	var ids []string
	for _, session := range []string{"one", "two"} {
		result, err := engine.Ingest(ctx, Event{Kind: "handoff", Topic: "pending cache work", Session: session, Summary: "Private work for " + session})
		if err != nil || result.Action != "created" {
			t.Fatalf("session %s: %+v %v", session, result, err)
		}
		ids = append(ids, result.ID)
	}
	if ids[0] == ids[1] {
		t.Fatal("same-topic handoffs shared a canonical record")
	}
	before, err := engine.Handoff(ctx, HandoffRequest{Session: "one"})
	if err != nil || len(before) != 1 {
		t.Fatalf("session one: %+v %v", before, err)
	}
	wrong, err := engine.Ingest(ctx, Event{Kind: "feedback", Target: ids[0], Session: "two", Rating: "helpful"})
	if err != nil || wrong.Action != "rejected" {
		t.Fatalf("foreign feedback transferred private memory: %+v %v", wrong, err)
	}
	if _, err := engine.Ingest(ctx, Event{Kind: "feedback", Target: ids[0], Rating: "helpful"}); err != nil {
		t.Fatal(err)
	}
	after, err := engine.Handoff(ctx, HandoffRequest{Session: "one"})
	if err != nil || len(after) != 1 || after[0].ExpiresAt != before[0].ExpiresAt || after[0].Kind != "handoff" || after[0].Helpful != 1 {
		t.Fatalf("feedback changed private lifetime: %+v %v", after, err)
	}
	other, err := engine.Handoff(ctx, HandoffRequest{Session: "two"})
	if err != nil || len(other) != 1 || strings.Contains(other[0].Content, "for one") {
		t.Fatalf("cross-session recall: %+v %v", other, err)
	}
}

func TestLegacyDecoderPreservesEditedAutomaticNotes(t *testing.T) {
	engine, _ := fixtureEngine(t)
	result, err := engine.Ingest(context.Background(), Event{Kind: "lesson", Topic: "build", Summary: "Keep generated prerequisites"})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(engine.options.KnowledgeRoot, filepath.FromSlash(result.Path))
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	codec := okfv01.Codec{}
	doc, err := codec.Parse(result.Path, raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := DecodeAutomaticDocument(doc, []string{engine.scope}); !ok {
		t.Fatal("valid engine-owned legacy document rejected")
	}
	if _, ok := DecodeAutomaticDocument(doc, []string{"another-owner"}); ok {
		t.Fatal("legacy decoder crossed owner aliases")
	}
	edited, err := codec.Parse(result.Path, append(raw, []byte("\nHuman annotation: preserve this byte sequence.\n")...))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := DecodeAutomaticDocument(edited, []string{engine.scope}); ok {
		t.Fatal("edited automatic document was silently adopted")
	}
}

func TestRecordFreshnessUsesBoundOriginAndEvidenceReset(t *testing.T) {
	root := reducerSource(t)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	first := preparedForTest(t, root, Event{Kind: "query", Query: "policy", Session: "one", Evidence: []Evidence{{Path: "cache.go", Symbol: "Policy"}}})
	in := FoldInput{Prepared: first, ID: RecordID("owner", first.TopicKey, ""), Scope: "owner", Now: now}
	out, err := Fold(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	second := first.Event
	second.Evidence = append([]Evidence(nil), first.Event.Evidence...)
	second.Session = "two"
	in.Prepared, in.Previous = preparedForTest(t, root, second), &out.Records[0]
	verified, err := Fold(context.Background(), in)
	if err != nil || verified.Result.Status != "verified" {
		t.Fatalf("repeated current evidence: %+v %v", verified, err)
	}
	foreign := reducerSource(t)
	if err := os.WriteFile(filepath.Join(foreign, "cache.go"), []byte("package cache\nfunc Policy() string { return \"foreign\" }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := RecordFreshness(verified.Records[0], foreign, now, nil); got != "stale" {
		t.Fatalf("foreign root reported %s", got)
	}
	if err := os.WriteFile(filepath.Join(root, "cache.go"), []byte("package cache\nfunc Policy() string { return \"changed\" }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	second.Session, second.Evidence[0].ContentHash = "three", ""
	in.Prepared, in.Previous = preparedForTest(t, root, second), &verified.Records[0]
	reset, err := Fold(context.Background(), in)
	if err != nil || reset.Result.Status != "observed" || reset.Records[0].Observations != 1 {
		t.Fatalf("changed evidence inherited verification: %+v %v", reset, err)
	}
}

func TestHandoffTargetCannotDropPrivateSession(t *testing.T) {
	engine, _ := fixtureEngine(t)
	ctx := context.Background()
	created, err := engine.Ingest(ctx, Event{Kind: "handoff", Session: "private", Topic: "pending investigation", Summary: "Private diagnostic sequence"})
	if err != nil {
		t.Fatal(err)
	}
	rejected, err := engine.Ingest(ctx, Event{Kind: "lesson", Target: created.ID, Summary: "Convert private content into project advice"})
	if err != nil || rejected.Action != "rejected" {
		t.Fatalf("handoff privacy downgraded: %+v %v", rejected, err)
	}
	if _, err := engine.Ingest(ctx, Event{Kind: "handoff", Target: created.ID, Summary: "Private follow-up without repeated session field"}); err != nil {
		t.Fatal(err)
	}
	foreign, err := engine.Handoff(ctx, HandoffRequest{Session: "another"})
	if err != nil || len(foreign) != 0 {
		t.Fatalf("targeted update dropped session privacy: %+v %v", foreign, err)
	}
	own, err := engine.Handoff(ctx, HandoffRequest{Session: "private"})
	if err != nil || len(own) != 1 {
		t.Fatalf("private owner lost updated handoff: %+v %v", own, err)
	}
}

func TestPrepareRejectsUnrenderableObservationBeforeRetention(t *testing.T) {
	root := reducerSource(t)
	for _, event := range []Event{
		{Kind: "query", Query: strings.Repeat("q", maxSummaryBytes), Evidence: []Evidence{{Path: "cache.go"}}},
		{Kind: "tool_result", Command: strings.Repeat("c", maxSummaryBytes), Outcome: "failure"},
		{Kind: "lesson", Summary: strings.Repeat("s", maxSummaryBytes-1), Cause: "reported cause"},
	} {
		prepared, result, err := Prepare(context.Background(), event, PrepareOptions{SourceRoot: root})
		if err != nil || result.Action != "rejected" || !reflect.DeepEqual(prepared, PreparedEvent{}) {
			t.Fatalf("unrenderable %s observation entered journal preparation: result=%+v err=%v", event.Kind, result, err)
		}
	}
}
