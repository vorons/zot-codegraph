package main

import (
	"strings"
	"sync"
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
