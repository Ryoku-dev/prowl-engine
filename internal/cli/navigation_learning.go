package cli

import (
	"context"
	"os"
	"reflect"
	"time"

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
	engine, err := learning.ForWorkspace(ws)
	if err != nil || !engine.Enabled() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	_, _ = engine.ObserveQuery(ctx, os.Getenv("PROWL_SESSION_ID"), question, evidence)
}
