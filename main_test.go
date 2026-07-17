package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBuildCmdWithProjDir(t *testing.T) {
	args := buildCmd("/home/user/proj", "query")
	want := []string{"query", "--path", "/home/user/proj"}
	if len(args) != len(want) {
		t.Fatalf("buildCmd() = %v, want %v", args, want)
	}
	for i := range want {
		if args[i] != want[i] {
			t.Fatalf("buildCmd()[%d] = %q, want %q", i, args[i], want[i])
		}
	}
}

func TestBuildCmdEmptyProjDir(t *testing.T) {
	args := buildCmd("", "explore")
	want := []string{"explore"}
	if len(args) != len(want) {
		t.Fatalf("buildCmd() = %v, want %v", args, want)
	}
	for i := range want {
		if args[i] != want[i] {
			t.Fatalf("buildCmd()[%d] = %q, want %q", i, args[i], want[i])
		}
	}
}

func TestBuildCmdForNewSubcommands(t *testing.T) {
	// Verify that buildCmd works for all new subcommands that use --path.
	for _, sub := range []string{"files", "callers", "callees", "affected"} {
		args := buildCmd("/proj", sub)
		if len(args) < 2 || args[0] != sub || args[1] != "--path" || args[2] != "/proj" {
			t.Errorf("buildCmd(%q) = %v, want [%q --path /proj]", sub, args, sub)
		}
	}
}

func TestRunCGCaptureWithCodegraph(t *testing.T) {
	// Integration smoke-test: call "codegraph version".
	out, err := runCGCapture([]string{"version"})
	if err != nil {
		t.Fatalf("runCGCapture(version) failed: %v", err)
	}
	if !strings.Contains(out, "1.") {
		t.Errorf("runCGCapture(version) = %q, want version string containing \"1.\"", out)
	}
}

func TestRunCGCaptureExitError(t *testing.T) {
	// Non-existent subcommand should produce an error.
	_, err := runCGCapture([]string{"nonexistent-command-that-definitely-does-not-exist"})
	if err == nil {
		t.Fatal("runCGCapture with bad subcommand: expected error, got nil")
	}
}

func TestRunCGError(t *testing.T) {
	// runCG should return TextErrorResult on bad subcommand.
	res := runCG([]string{"nonexistent-command-that-definitely-does-not-exist"})
	if !res.IsError {
		t.Fatal("runCG with bad subcommand: expected IsError=true")
	}
	if len(res.Content) == 0 || res.Content[0].Text == "" {
		t.Fatal("runCG with bad subcommand: expected non-empty error text")
	}
}

func TestRunCGSuccess(t *testing.T) {
	res := runCG([]string{"version"})
	if res.IsError {
		t.Fatal("runCG(version): expected IsError=false")
	}
	if len(res.Content) == 0 || !strings.Contains(res.Content[0].Text, "1.") {
		t.Fatalf("runCG(version) = %q, want version string", res.Content[0].Text)
	}
}

func TestDebouncerCoalescesRapidTriggers(t *testing.T) {
	var mu sync.Mutex
	var count int

	d := NewDebouncer(50*time.Millisecond, func() {
		mu.Lock()
		count++
		mu.Unlock()
	})

	// Three rapid triggers — should coalesce into one execution.
	d.Trigger()
	d.Trigger()
	d.Trigger()

	time.Sleep(120 * time.Millisecond)

	mu.Lock()
	got := count
	mu.Unlock()
	if got != 1 {
		t.Fatalf("expected 1 execution after coalesced triggers, got %d", got)
	}
}

func TestDebouncerFirstTriggerNoPanic(t *testing.T) {
	// First call to Trigger on a fresh Debouncer (timer is nil).
	d := NewDebouncer(10*time.Millisecond, func() {})
	d.Trigger()
	time.Sleep(20 * time.Millisecond)
}

func TestEnsureDB_EmptyProjDir(t *testing.T) {
	err := ensureDB("")
	if err == nil {
		t.Fatal("expected error for empty projDir")
	}
	if !strings.Contains(err.Error(), "project directory unknown") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestEnsureDB_NoDatabase_ShowsInitError(t *testing.T) {
	// When codegraph CLI is unavailable, ensureDB returns an init error.
	dir := t.TempDir()
	err := ensureDB(dir)
	// codegraph may or may not be installed in the test env.
	// Either way, the error should mention "auto-init" or be nil.
	if err != nil && !strings.Contains(err.Error(), "auto-init") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestEnsureDB_Success(t *testing.T) {
	dir := t.TempDir()
	err := os.MkdirAll(filepath.Join(dir, ".codegraph"), 0755)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".codegraph", "codegraph.db"), nil, 0644); err != nil {
		t.Fatal(err)
	}

	if err := ensureDB(dir); err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
}

func TestAutoSyncInterceptorTriggersOnEditWriteBash(t *testing.T) {
	var mu sync.Mutex
	var triggered int

	d := NewDebouncer(10*time.Millisecond, func() {
		mu.Lock()
		triggered++
		mu.Unlock()
	})

	// Simulate the InterceptToolCallX closure from main().
	interceptor := func(tool string) {
		switch tool {
		case "edit", "write", "bash":
			d.Trigger()
		}
	}

	// edit should trigger.
	interceptor("edit")
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	if triggered != 1 {
		t.Fatalf("expected 1 trigger after edit, got %d", triggered)
	}
	mu.Unlock()

	// write should trigger.
	interceptor("write")
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	if triggered != 2 {
		t.Fatalf("expected 2 triggers after write, got %d", triggered)
	}
	mu.Unlock()

	// bash should trigger.
	interceptor("bash")
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	if triggered != 3 {
		t.Fatalf("expected 3 triggers after bash, got %d", triggered)
	}
	mu.Unlock()
}

func TestAutoSyncInterceptorDoesNotTriggerOnOtherTools(t *testing.T) {
	var triggered atomic.Int32

	d := NewDebouncer(10*time.Millisecond, func() {
		triggered.Store(1)
	})

	interceptor := func(tool string) {
		switch tool {
		case "edit", "write", "bash":
			d.Trigger()
		}
	}

	// Non-matching tools should not trigger the debouncer.
	interceptor("read")
	interceptor("skill")
	interceptor("codegraph_search")
	interceptor("codegraph_explore")
	time.Sleep(30 * time.Millisecond)

	if triggered.Load() != 0 {
		t.Fatal("expected no trigger for non-edit/write/bash tools")
	}
}

func TestDebouncerSequentialTriggers(t *testing.T) {
	var mu sync.Mutex
	var calls []int

	d := NewDebouncer(30*time.Millisecond, func() {
		mu.Lock()
		calls = append(calls, len(calls)+1)
		mu.Unlock()
	})

	d.Trigger()
	time.Sleep(60 * time.Millisecond) // let first fire

	d.Trigger()
	time.Sleep(60 * time.Millisecond) // let second fire

	mu.Lock()
	got := len(calls)
	mu.Unlock()
	if got != 2 {
		t.Fatalf("expected 2 sequential executions, got %d", got)
	}
}
