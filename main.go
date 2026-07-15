package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/patriceckhart/zot/packages/agent/ext"
)

func main() {
	e := ext.New("zot-codegraph", "1.2.0")

	var (
		mu        sync.Mutex
		projDir   string
		syncTimer *time.Timer
	)

	getProjDir := func() string {
		mu.Lock()
		defer mu.Unlock()
		return projDir
	}

	// scheduleSync triggers a debounced codegraph sync (2s after last trigger).
	// Safe to call from any goroutine.
	scheduleSync := func() {
		pd := getProjDir()
		if pd == "" {
			return
		}
		mu.Lock()
		if syncTimer != nil {
			syncTimer.Stop()
		}
		syncTimer = time.AfterFunc(2*time.Second, func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "codegraph", "sync", pd)
			out, err := cmd.CombinedOutput()
			if err != nil {
				e.Logf("auto-sync: %v — %s", err, strings.TrimSpace(string(out)))
			} else {
				e.Logf("auto-sync: done — %s", strings.TrimSpace(string(out)))
			}
		})
		mu.Unlock()
	}

	e.OnHello(func(host ext.HostInfo) {
		mu.Lock()
		projDir = host.CWD
		mu.Unlock()
	})

	// Auto-sync: after each edit/write/bash call schedule a debounced sync.
	e.InterceptToolCallX(func(tool string, args json.RawMessage) ext.ToolCallDecision {
		switch tool {
		case "edit", "write", "bash":
			scheduleSync()
		}
		return ext.ToolCallDecision{}
	})

	// Slash command: /codegraph [sync|status|files|reindex]
	e.Command("codegraph", "CodeGraph utilities: sync, status, files, reindex",
		func(args string) ext.Response {
			args = strings.TrimSpace(args)
			parts := strings.Fields(args)
			if len(parts) == 0 {
				return ext.Errorf("usage: /codegraph [sync|status|files|reindex]")
			}
			sub := parts[0]
			pd := getProjDir()

			switch sub {
			case "sync":
				cmd := []string{"sync"}
				if pd != "" {
					cmd = append(cmd, pd)
				}
				out, err := runCGCapture(cmd)
				if err != nil {
					return ext.Errorf("sync failed: %s", err)
				}
				return ext.Display(out)

			case "status":
				cmd := []string{"status"}
				if pd != "" {
					cmd = append(cmd, pd)
				}
				out, err := runCGCapture(cmd)
				if err != nil {
					return ext.Errorf("status failed: %s", err)
				}
				return ext.Display(out)

			case "files":
				cmd := buildCmd(pd, "files")
				out, err := runCGCapture(cmd)
				if err != nil {
					return ext.Errorf("files failed: %s", err)
				}
				return ext.Display(out)

			case "reindex":
				cmd := []string{"index"}
				if pd != "" {
					cmd = append(cmd, pd)
				}
				out, err := runCGCapture(cmd)
				if err != nil {
					return ext.Errorf("reindex failed: %s", err)
				}
				return ext.Display(out)

			default:
				return ext.Errorf("unknown subcommand %q — use sync, status, files, or reindex", sub)
			}
		},
	)

	// ---- Tools ----

	// codegraph_search — full-text symbol search via codegraph query
	e.Tool("codegraph_search",
		"Search for symbols in the codebase using full-text search (FTS5). "+
			"Returns matching symbol names, kinds, and file locations. "+
			"Use this instead of grep/bash when you know what you're looking for.",
		json.RawMessage(`{
			"type": "object",
			"properties": {
				"query": {"type": "string", "description": "Symbol name or pattern to search for"},
				"limit": {"type": "integer", "description": "Maximum results (default 10)"},
				"kind": {"type": "string", "description": "Filter by node kind: function, class, method, interface, variable, etc."}
			},
			"required": ["query"]
		}`),
		func(args json.RawMessage) ext.ToolResult {
			var in struct {
				Query string `json:"query"`
				Limit int    `json:"limit,omitempty"`
				Kind  string `json:"kind,omitempty"`
			}
			if err := json.Unmarshal(args, &in); err != nil {
				return ext.TextErrorResult("invalid arguments: " + err.Error())
			}
			if in.Query == "" {
				return ext.TextErrorResult("query is required")
			}
			cmd := buildCmd(getProjDir(), "query")
			if in.Limit > 0 {
				cmd = append(cmd, "--limit", fmt.Sprintf("%d", in.Limit))
			} else {
				cmd = append(cmd, "--limit", "10")
			}
			if in.Kind != "" {
				cmd = append(cmd, "--kind", in.Kind)
			}
			cmd = append(cmd, in.Query)
			e.Logf("search: query=%q limit=%d kind=%q", in.Query, in.Limit, in.Kind)
			return runCG(cmd)
		},
	)

	// codegraph_explore — one-shot relevant source + call paths
	e.Tool("codegraph_explore",
		"Explore an area of the codebase: returns relevant source code, "+
			"call paths between symbols, and file locations in one shot. "+
			"Same output as the codegraph_explore MCP tool. "+
			"Use this as the primary tool for understanding how code works.",
		json.RawMessage(`{
			"type": "object",
			"properties": {
				"query": {"type": "string", "description": "What to explore — a symbol name, a concept, or a question about the codebase"},
				"max_files": {"type": "integer", "description": "Maximum number of files to include source from"}
			},
			"required": ["query"]
		}`),
		func(args json.RawMessage) ext.ToolResult {
			var in struct {
				Query    string `json:"query"`
				MaxFiles int    `json:"max_files,omitempty"`
			}
			if err := json.Unmarshal(args, &in); err != nil {
				return ext.TextErrorResult("invalid arguments: " + err.Error())
			}
			if in.Query == "" {
				return ext.TextErrorResult("query is required")
			}
			cmd := buildCmd(getProjDir(), "explore")
			if in.MaxFiles > 0 {
				cmd = append(cmd, "--max-files", fmt.Sprintf("%d", in.MaxFiles))
			}
			cmd = append(cmd, in.Query)
			e.Logf("explore: query=%q max_files=%d", in.Query, in.MaxFiles)
			return runCG(cmd)
		},
	)

	// codegraph_impact — impact analysis for a symbol
	e.Tool("codegraph_impact",
		"Analyze what code is affected by changing a symbol. "+
			"Returns callers (what calls this), callees (what this calls), "+
			"and the full impact radius. Use before making changes to understand blast radius.",
		json.RawMessage(`{
			"type": "object",
			"properties": {
				"symbol": {"type": "string", "description": "Symbol name to analyze (function, class, method, etc.)"},
				"depth": {"type": "integer", "description": "Traversal depth (default 2)"}
			},
			"required": ["symbol"]
		}`),
		func(args json.RawMessage) ext.ToolResult {
			var in struct {
				Symbol string `json:"symbol"`
				Depth  int    `json:"depth,omitempty"`
			}
			if err := json.Unmarshal(args, &in); err != nil {
				return ext.TextErrorResult("invalid arguments: " + err.Error())
			}
			if in.Symbol == "" {
				return ext.TextErrorResult("symbol is required")
			}
			cmd := buildCmd(getProjDir(), "impact")
			if in.Depth > 0 {
				cmd = append(cmd, "--depth", fmt.Sprintf("%d", in.Depth))
			} else {
				cmd = append(cmd, "--depth", "2")
			}
			cmd = append(cmd, in.Symbol)
			e.Logf("impact: symbol=%q depth=%d", in.Symbol, in.Depth)
			return runCG(cmd)
		},
	)

	// codegraph_node — symbol source + caller/callee trail
	e.Tool("codegraph_node",
		"Get one symbol's full definition source plus its caller and callee trail. "+
			"Also works as a file reader with line numbers and dependent symbols. "+
			"Use when you need a specific function/class definition and its connections.",
		json.RawMessage(`{
			"type": "object",
			"properties": {
				"name": {"type": "string", "description": "Symbol name to look up"},
				"file": {"type": "string", "description": "File path to read with symbol annotations (disambiguates symbol to a file)"},
				"offset": {"type": "integer", "description": "File mode: 1-based start line"},
				"limit": {"type": "integer", "description": "File mode: maximum lines to show"}
			}
		}`),
		func(args json.RawMessage) ext.ToolResult {
			var in struct {
				Name   string `json:"name,omitempty"`
				File   string `json:"file,omitempty"`
				Offset int    `json:"offset,omitempty"`
				Limit  int    `json:"limit,omitempty"`
			}
			if err := json.Unmarshal(args, &in); err != nil {
				return ext.TextErrorResult("invalid arguments: " + err.Error())
			}
			if in.Name == "" && in.File == "" {
				return ext.TextErrorResult("either name or file is required")
			}
			cmd := buildCmd(getProjDir(), "node")
			if in.File != "" {
				cmd = append(cmd, "--file", in.File)
			}
			if in.Offset > 0 {
				cmd = append(cmd, "--offset", fmt.Sprintf("%d", in.Offset))
			}
			if in.Limit > 0 {
				cmd = append(cmd, "--limit", fmt.Sprintf("%d", in.Limit))
			}
			if in.Name != "" {
				cmd = append(cmd, in.Name)
			}
			e.Logf("node: name=%q file=%q offset=%d limit=%d", in.Name, in.File, in.Offset, in.Limit)
			return runCG(cmd)
		},
	)

	// codegraph_files — project file structure
	e.Tool("codegraph_files",
		"Show the project file structure from the codegraph index. "+
			"Returns a tree of files with metadata (language, symbol counts). "+
			"Use to understand project layout instead of bash find/ls.",
		json.RawMessage(`{
			"type": "object",
			"properties": {
				"max_depth": {"type": "integer", "description": "Maximum directory depth for tree"},
				"filter": {"type": "string", "description": "Filter to files under this directory"}
			}
		}`),
		func(args json.RawMessage) ext.ToolResult {
			var in struct {
				MaxDepth int    `json:"max_depth,omitempty"`
				Filter   string `json:"filter,omitempty"`
			}
			if err := json.Unmarshal(args, &in); err != nil {
				return ext.TextErrorResult("invalid arguments: " + err.Error())
			}
			cmd := buildCmd(getProjDir(), "files")
			if in.MaxDepth > 0 {
				cmd = append(cmd, "--max-depth", fmt.Sprintf("%d", in.MaxDepth))
			}
			if in.Filter != "" {
				cmd = append(cmd, "--filter", in.Filter)
			}
			e.Logf("files: max_depth=%d filter=%q", in.MaxDepth, in.Filter)
			return runCG(cmd)
		},
	)

	// codegraph_callers — find all functions that call a symbol
	e.Tool("codegraph_callers",
		"Find all functions and methods that call a specific symbol. "+
			"Use to understand who depends on a function before refactoring. "+
			"More focused than impact — returns only callers without callees.",
		json.RawMessage(`{
			"type": "object",
			"properties": {
				"symbol": {"type": "string", "description": "Symbol name to find callers for"},
				"limit": {"type": "integer", "description": "Maximum results (default 20)"}
			},
			"required": ["symbol"]
		}`),
		func(args json.RawMessage) ext.ToolResult {
			var in struct {
				Symbol string `json:"symbol"`
				Limit  int    `json:"limit,omitempty"`
			}
			if err := json.Unmarshal(args, &in); err != nil {
				return ext.TextErrorResult("invalid arguments: " + err.Error())
			}
			if in.Symbol == "" {
				return ext.TextErrorResult("symbol is required")
			}
			cmd := buildCmd(getProjDir(), "callers")
			if in.Limit > 0 {
				cmd = append(cmd, "--limit", fmt.Sprintf("%d", in.Limit))
			} else {
				cmd = append(cmd, "--limit", "20")
			}
			cmd = append(cmd, in.Symbol)
			e.Logf("callers: symbol=%q limit=%d", in.Symbol, in.Limit)
			return runCG(cmd)
		},
	)

	// codegraph_callees — find all functions that a symbol calls
	e.Tool("codegraph_callees",
		"Find all functions and methods that a specific symbol calls. "+
			"Use to understand a function's dependencies. "+
			"More focused than impact — returns only callees without callers.",
		json.RawMessage(`{
			"type": "object",
			"properties": {
				"symbol": {"type": "string", "description": "Symbol name to find callees for"},
				"limit": {"type": "integer", "description": "Maximum results (default 20)"}
			},
			"required": ["symbol"]
		}`),
		func(args json.RawMessage) ext.ToolResult {
			var in struct {
				Symbol string `json:"symbol"`
				Limit  int    `json:"limit,omitempty"`
			}
			if err := json.Unmarshal(args, &in); err != nil {
				return ext.TextErrorResult("invalid arguments: " + err.Error())
			}
			if in.Symbol == "" {
				return ext.TextErrorResult("symbol is required")
			}
			cmd := buildCmd(getProjDir(), "callees")
			if in.Limit > 0 {
				cmd = append(cmd, "--limit", fmt.Sprintf("%d", in.Limit))
			} else {
				cmd = append(cmd, "--limit", "20")
			}
			cmd = append(cmd, in.Symbol)
			e.Logf("callees: symbol=%q limit=%d", in.Symbol, in.Limit)
			return runCG(cmd)
		},
	)

	// codegraph_affected — find test files affected by changes
	e.Tool("codegraph_affected",
		"Find test files affected by changes to source files. "+
			"Use before running tests to understand which test files need "+
			"to pass after a change.",
		json.RawMessage(`{
			"type": "object",
			"properties": {
				"files": {"type": "string", "description": "Space-separated list of changed source files (e.g. 'src/foo.go src/bar.go')"},
				"depth": {"type": "integer", "description": "Max dependency traversal depth (default 5)"},
				"filter": {"type": "string", "description": "Custom glob filter for test files (e.g. 'e2e/*.spec.ts')"}
			},
			"required": ["files"]
		}`),
		func(args json.RawMessage) ext.ToolResult {
			var in struct {
				Files  string `json:"files"`
				Depth  int    `json:"depth,omitempty"`
				Filter string `json:"filter,omitempty"`
			}
			if err := json.Unmarshal(args, &in); err != nil {
				return ext.TextErrorResult("invalid arguments: " + err.Error())
			}
			if in.Files == "" {
				return ext.TextErrorResult("files is required")
			}
			cmd := buildCmd(getProjDir(), "affected")
			if in.Depth > 0 {
				cmd = append(cmd, "--depth", fmt.Sprintf("%d", in.Depth))
			} else {
				cmd = append(cmd, "--depth", "5")
			}
			if in.Filter != "" {
				cmd = append(cmd, "--filter", in.Filter)
			}
			cmd = append(cmd, strings.Fields(in.Files)...)
			e.Logf("affected: files=%q depth=%d filter=%q", in.Files, in.Depth, in.Filter)
			return runCG(cmd)
		},
	)

	// codegraph_sync — manually sync index
	e.Tool("codegraph_sync",
		"Sync the codegraph index with current filesystem state. "+
			"Use after editing files to bring the index up to date before "+
			"searching or exploring. The extension auto-syncs after edit/write/bash, "+
			"but this tool provides explicit manual control.",
		json.RawMessage(`{
			"type": "object",
			"properties": {}
		}`),
		func(args json.RawMessage) ext.ToolResult {
			pd := getProjDir()
			cmd := []string{"sync"}
			if pd != "" {
				cmd = append(cmd, pd)
			}
			e.Logf("sync: manual sync")
			return runCG(cmd)
		},
	)

	// codegraph_status — index status
	e.Tool("codegraph_status",
		"Show the codegraph index status and statistics. "+
			"Returns file count, symbol count, pending changes, "+
			"and database size. Use to check if the index needs syncing.",
		json.RawMessage(`{
			"type": "object",
			"properties": {}
		}`),
		func(args json.RawMessage) ext.ToolResult {
			pd := getProjDir()
			cmd := []string{"status"}
			if pd != "" {
				cmd = append(cmd, pd)
			}
			e.Logf("status: index status")
			return runCG(cmd)
		},
	)

	if err := e.Run(); err != nil {
		e.Logf("fatal: %v", err)
	}
}

// buildCmd builds the base codegraph CLI args with the subcommand and --path.
func buildCmd(projDir string, subcmd string) []string {
	cmd := []string{subcmd}
	if projDir != "" {
		cmd = append(cmd, "--path", projDir)
	}
	return cmd
}

// runCG shells out to the codegraph CLI with a 30s timeout and returns the result.
func runCG(args []string) ext.ToolResult {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "codegraph", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return ext.TextErrorResult(msg)
	}
	return ext.TextResult(string(out))
}

// runCGCapture is like runCG but returns (string, error) for use in
// slash-command handlers where we need ext.Response, not ext.ToolResult.
func runCGCapture(args []string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "codegraph", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("%s", msg)
	}
	return string(out), nil
}
