package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerJavaScriptQualifiedMethods(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	source := "class First { run() {} }\nclass Second { run() {} method() { const local = { run() {} }; } }\n"
	if err := os.WriteFile(filepath.Join(root, "app.js"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: "Second.run"})
	if err != nil {
		t.Fatal(err)
	}
	var hits []struct {
		Name   string `json:"name"`
		Parent string `json:"parent"`
	}
	if err := json.Unmarshal(result.Result, &hits); err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Name != "run" || hits[0].Parent != "Second" {
		t.Fatalf("qualified JavaScript method: %s", result.Result)
	}
}

func TestWorkerJavaQualifiedMethods(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "App.java"), []byte("class First { void run() {} } class Second { void run() {} }"), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: "Second.run"})
	if err != nil {
		t.Fatal(err)
	}
	var hits []struct {
		Name   string `json:"name"`
		Parent string `json:"parent"`
	}
	if err := json.Unmarshal(result.Result, &hits); err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Name != "run" || hits[0].Parent != "Second" {
		t.Fatalf("qualified Java method: %s", result.Result)
	}
}

func TestWorkerCSharpQualifiedMethods(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "App.cs"), []byte("class First { void Run() {} } class Second { void Run() {} }"), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: "Second.Run"})
	if err != nil {
		t.Fatal(err)
	}
	var hits []struct {
		Name   string `json:"name"`
		Parent string `json:"parent"`
	}
	if err := json.Unmarshal(result.Result, &hits); err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Name != "Run" || hits[0].Parent != "Second" {
		t.Fatalf("qualified C# method: %s", result.Result)
	}
}

func TestWorkerPHPQualifiedMethods(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "app.php"), []byte("<?php class First { function run() {} } class Second { function run() {} }"), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: "Second::run"})
	if err != nil {
		t.Fatal(err)
	}
	var hits []struct {
		Name   string `json:"name"`
		Parent string `json:"parent"`
	}
	if err := json.Unmarshal(result.Result, &hits); err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Name != "run" || hits[0].Parent != "Second" {
		t.Fatalf("qualified PHP method: %s", result.Result)
	}
}

func TestWorkerKotlinQualifiedMethods(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "App.kt"), []byte("class First { fun run() {} }\nclass Second { fun run() {} }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: "Second.run"})
	if err != nil {
		t.Fatal(err)
	}
	var hits []struct {
		Name   string `json:"name"`
		Parent string `json:"parent"`
	}
	if err := json.Unmarshal(result.Result, &hits); err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Name != "run" || hits[0].Parent != "Second" {
		t.Fatalf("qualified Kotlin method: %s", result.Result)
	}
}

func TestWorkerDartQualifiedMethods(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "app.dart"), []byte("class First { void run() {} }\nclass Second { void run() {} }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: "Second.run"})
	if err != nil {
		t.Fatal(err)
	}
	var hits []struct {
		Name   string `json:"name"`
		Parent string `json:"parent"`
	}
	if err := json.Unmarshal(result.Result, &hits); err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Name != "run" || hits[0].Parent != "Second" {
		t.Fatalf("qualified Dart method: %s", result.Result)
	}
}

func TestWorkerSwiftQualifiedMethods(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "App.swift"), []byte("struct First { func run() {} }\nstruct Second { func run() {} }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: "Second.run"})
	if err != nil {
		t.Fatal(err)
	}
	var hits []struct {
		Name   string `json:"name"`
		Parent string `json:"parent"`
	}
	if err := json.Unmarshal(result.Result, &hits); err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Name != "run" || hits[0].Parent != "Second" {
		t.Fatalf("qualified Swift method: %s", result.Result)
	}
}
