package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"reflect"
	"time"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/neur0map/prowl/internal/workspace"
)

func observeNavigation(ctx context.Context, ws *workspace.Workspace, question string, value any) {
	if question == "" || len(question) > 2048 {
		return
	}
	var evidence []learning.Evidence
	rows := reflect.ValueOf(value)
	if rows.Kind() == reflect.Struct {
		rows = rows.FieldByName("Matches")
	}
	if !rows.IsValid() || rows.Kind() != reflect.Slice {
		return
	}
	for i := 0; i < rows.Len() && len(evidence) < 4; i++ {
		row := rows.Index(i)
		if row.Kind() == reflect.Pointer {
			if row.IsNil() {
				continue
			}
			row = row.Elem()
		}
		if row.Kind() != reflect.Struct {
			continue
		}
		file := row.FieldByName("File")
		if !file.IsValid() || file.Kind() != reflect.String || file.String() == "" {
			continue
		}
		line := row.FieldByName("Line")
		if !line.IsValid() {
			line = row.FieldByName("StartLine")
		}
		if !line.IsValid() || !line.CanInt() || line.Int() < 1 {
			continue
		}
		end := int(line.Int())
		if field := row.FieldByName("EndLine"); field.IsValid() && field.CanInt() && field.Int() >= line.Int() {
			end = int(field.Int())
		}
		evidence = append(evidence, learning.Evidence{Path: file.String(), LineStart: int(line.Int()), LineEnd: end})
	}
	if len(evidence) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	b, err := application.OpenBrain(application.WithRoot(ctx, ws.Root), ".")
	if err != nil {
		return
	}
	defer b.Close()
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return
	}
	event := learning.Event{Version: 1, Kind: "query", Origin: "navigation", Query: question, Evidence: evidence, Session: application.SessionID(ctx), ProducerID: "cli-navigation", Epoch: "v1", EventID: hex.EncodeToString(id[:])}
	observation, err := brainObservation(b, event)
	if err == nil {
		_, _ = b.Catalog.Observe(ctx, observation)
	}
}
