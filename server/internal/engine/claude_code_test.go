package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mizaawa/mewhub/server/internal/protocol"
)

func writeMockClaudeScript(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "mock-claude")
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatalf("write mock claude: %v", err)
	}
	return p
}

func TestClaudeCodeRuntimeIsolationFilesAndCapabilities(t *testing.T) {
	mockBin := writeMockClaudeScript(t, "#!/bin/sh\necho '2.1.76 (Claude Code)'\n")
	codexHome := t.TempDir()
	skillsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(skillsDir, "deploy.md"), []byte("# Deploy\n"), 0o644); err != nil {
		t.Fatalf("write flat skill: %v", err)
	}
	nested := filepath.Join(skillsDir, "review-pr")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatalf("mkdir nested skill: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nested, "SKILL.md"), []byte("# Review PR\n"), 0o644); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}

	adapter := &ClaudeCodeAdapter{BinaryPath: mockBin}
	if adapter.ID() != EngineClaudeCode {
		t.Fatalf("ID() = %q, want %q", adapter.ID(), EngineClaudeCode)
	}
	caps := adapter.Capabilities()
	if !caps.Available || !caps.ThreadFork || !caps.StructuredDiff || !caps.GranularApproval || !caps.MCPNative || !caps.ImageInput || !caps.CostTelemetry || caps.MidTurnSteer || caps.ProtocolVersion != "stream-json-v1" {
		t.Fatalf("unexpected ClaudeCodeAdapter capabilities: %+v", caps)
	}

	w, err := adapter.StartWorker(context.Background(), LaunchConfig{
		SessionID:      "ses_files",
		WorkspacePath:  t.TempDir(),
		CodexHome:      codexHome,
		ProxyAddr:      "127.0.0.1:41234",
		ProviderID:     "p-anthropic",
		SessionToken:   "mht_v1.files.tok",
		ApprovalPolicy: "full_bypass",
		MCPServers: []MCPProxyTarget{
			{ID: "mcp_gh", Name: "GitHub", URL: "http://127.0.0.1:41234/mcp/mcp_gh"},
		},
		SkillsDirs: []string{skillsDir},
	}, Callbacks{})
	if err != nil {
		t.Fatalf("StartWorker: %v", err)
	}
	t.Cleanup(func() { _ = w.Close() })

	cfgDir := filepath.Join(codexHome, "claude_home")
	for _, fname := range []string{".claude.json", "settings.json", "mcp.json", "CLAUDE.md"} {
		info, err := os.Stat(filepath.Join(cfgDir, fname))
		if err != nil {
			t.Fatalf("missing %s: %v", fname, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %o, want 0600", fname, info.Mode().Perm())
		}
	}

	rawState, _ := os.ReadFile(filepath.Join(cfgDir, ".claude.json"))
	if !strings.Contains(string(rawState), `"hasCompletedOnboarding": true`) || !strings.Contains(string(rawState), `"bypassPermissionsModeAccepted": true`) {
		t.Fatalf("unexpected .claude.json: %s", string(rawState))
	}
	rawSettings, _ := os.ReadFile(filepath.Join(cfgDir, "settings.json"))
	if !strings.Contains(string(rawSettings), `"Bash"`) || !strings.Contains(string(rawSettings), `"mcp__*"`) {
		t.Fatalf("unexpected full_bypass settings.json: %s", string(rawSettings))
	}
	rawMCP, _ := os.ReadFile(filepath.Join(cfgDir, "mcp.json"))
	var mcpDoc struct {
		MCPServers map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(rawMCP, &mcpDoc); err != nil {
		t.Fatalf("unmarshal mcp.json: %v", err)
	}
	for _, name := range []string{"mcp_gh", "mewhub_web"} {
		srv, ok := mcpDoc.MCPServers[name]
		if !ok || srv.Type != "http" || srv.Headers["Authorization"] != "Bearer mht_v1.files.tok" {
			t.Fatalf("bad mcp server %q: %+v", name, srv)
		}
	}
	if mcpDoc.MCPServers["mewhub_web"].URL != "http://127.0.0.1:41234/mcp/mewhub_web" {
		t.Fatalf("unexpected mewhub_web url: %q", mcpDoc.MCPServers["mewhub_web"].URL)
	}
	for _, skillFile := range []string{"deploy.md", "review-pr.md"} {
		if _, err := os.Stat(filepath.Join(cfgDir, "commands", skillFile)); err != nil {
			t.Fatalf("expected synced skill command %s: %v", skillFile, err)
		}
	}

	// Configured MCP statuses before first turn.
	statuses, err := w.(MCPInspectableWorker).ListMCPStatus(context.Background())
	if err != nil || len(statuses) != 2 {
		t.Fatalf("ListMCPStatus before init = %+v, err=%v", statuses, err)
	}
	if err := w.(MCPInspectableWorker).ReloadMCPServers(context.Background()); err != nil {
		t.Fatalf("ReloadMCPServers: %v", err)
	}
}

func TestClaudeCodeStreamingToolsDiffCollabAndUsage(t *testing.T) {
	envFile := filepath.Join(t.TempDir(), "env.json")
	argsFile := filepath.Join(t.TempDir(), "args.json")
	mockBin := writeMockClaudeScript(t, fmt.Sprintf(`#!/usr/bin/env python3
import json, os, sys

with open(%q, "w") as f:
    json.dump(dict(os.environ), f)
with open(%q, "w") as f:
    json.dump(sys.argv[1:], f)

def emit(obj):
    print(json.dumps(obj), flush=True)

emit({"type": "system", "subtype": "init", "session_id": "claude-real-1", "mcp_servers": [{"name": "mewhub_web", "status": "connected"}]})
emit({"type": "stream_event", "event": {"type": "message_start", "message": {"id": "m1"}}})
emit({"type": "stream_event", "event": {"type": "content_block_start", "index": 0, "content_block": {"type": "thinking"}}})
emit({"type": "stream_event", "event": {"type": "content_block_delta", "index": 0, "delta": {"type": "thinking_delta", "thinking": "Step 1. "}}})
emit({"type": "stream_event", "event": {"type": "content_block_delta", "index": 0, "delta": {"type": "thinking_delta", "thinking": "Step 2."}}})
emit({"type": "stream_event", "event": {"type": "content_block_start", "index": 1, "content_block": {"type": "text"}}})
emit({"type": "stream_event", "event": {"type": "content_block_delta", "index": 1, "delta": {"type": "text_delta", "text": "Hello "}}})
emit({"type": "stream_event", "event": {"type": "content_block_delta", "index": 1, "delta": {"type": "text_delta", "text": "Claude!"}}})
emit({
    "type": "assistant",
    "message": {
        "id": "m1",
        "model": "gemini-2.5-pro",
        "content": [
            {"type": "thinking", "thinking": "Step 1. Step 2."},
            {"type": "text", "text": "Hello Claude!"},
            {"type": "tool_use", "id": "tu_bash", "name": "Bash", "input": {"command": "echo hi", "description": "Run echo"}},
            {"type": "tool_use", "id": "tu_edit", "name": "Edit", "input": {"file_path": "main.go", "old_string": "oldLine\n", "new_string": "newLine\nline2\n"}},
            {"type": "tool_use", "id": "tu_read", "name": "Read", "input": {"file_path": "README.md"}},
            {"type": "tool_use", "id": "tu_mcp", "name": "mcp__mewhub_web__web_search", "input": {"query": "go"}},
            {"type": "tool_use", "id": "tu_task", "name": "Task", "input": {"description": "Scan repo", "subagent_type": "explorer", "prompt": "find files"}}
        ]
    }
})
emit({
    "type": "user",
    "message": {
        "content": [
            {"type": "tool_result", "tool_use_id": "tu_bash", "content": "hi\n"},
            {"type": "tool_result", "tool_use_id": "tu_edit", "content": "updated"},
            {"type": "tool_result", "tool_use_id": "tu_task", "content": [{"type": "text", "text": "found 3 files"}]}
        ]
    }
})
emit({
    "type": "result",
    "subtype": "success",
    "session_id": "claude-real-1",
    "total_cost_usd": 0.042,
    "usage": {"input_tokens": 100, "output_tokens": 50, "cache_read_input_tokens": 20, "cache_creation_input_tokens": 5}
})
`, envFile, argsFile))

	t.Setenv("OPENAI_API_KEY", "sk-must-not-leak")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "must-strip")

	var (
		mu     sync.Mutex
		events []Event
	)
	adapter := &ClaudeCodeAdapter{BinaryPath: mockBin}
	w, err := adapter.StartWorker(context.Background(), LaunchConfig{
		SessionID:       "ses_stream",
		WorkspacePath:   t.TempDir(),
		CodexHome:       t.TempDir(),
		ProxyAddr:       "127.0.0.1:41999",
		ProviderID:      "p-gemini",
		ModelID:         "gemini-2.5-pro",
		ReasoningEffort: "medium",
		SessionToken:    "mht_v1.stream.tok",
		ApprovalPolicy:  "full_bypass",
	}, Callbacks{
		OnEvent: func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("StartWorker: %v", err)
	}
	t.Cleanup(func() { _ = w.Close() })

	if _, err := w.StartTurn(context.Background(), TurnRequest{Prompt: "say hi"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	waitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, e := range events {
			if e.Type == protocol.EventTurnCompleted {
				return true
			}
		}
		return false
	}, "turn.completed")

	// Verify zero-leak env observed inside subprocess.
	rawEnv, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatalf("read env.json: %v", err)
	}
	var gotEnv map[string]string
	if err := json.Unmarshal(rawEnv, &gotEnv); err != nil {
		t.Fatalf("unmarshal env.json: %v", err)
	}
	if _, leaked := gotEnv["OPENAI_API_KEY"]; leaked {
		t.Fatalf("OPENAI_API_KEY leaked into Claude subprocess")
	}
	if _, leaked := gotEnv["ANTHROPIC_AUTH_TOKEN"]; leaked {
		t.Fatalf("ANTHROPIC_AUTH_TOKEN leaked into Claude subprocess")
	}
	if gotEnv["ANTHROPIC_BASE_URL"] != "http://127.0.0.1:41999/p/p-gemini" ||
		gotEnv["ANTHROPIC_API_KEY"] != "mht_v1.stream.tok" ||
		gotEnv["ANTHROPIC_MODEL"] != "gemini-2.5-pro" ||
		gotEnv["MAX_THINKING_TOKENS"] != "10000" ||
		gotEnv["IS_SANDBOX"] != "1" {
		t.Fatalf("unexpected Claude subprocess env: base=%q key=%q model=%q think=%q sandbox=%q",
			gotEnv["ANTHROPIC_BASE_URL"], gotEnv["ANTHROPIC_API_KEY"], gotEnv["ANTHROPIC_MODEL"], gotEnv["MAX_THINKING_TOKENS"], gotEnv["IS_SANDBOX"])
	}

	rawArgs, _ := os.ReadFile(argsFile)
	argsStr := string(rawArgs)
	for _, want := range []string{"-p", "stream-json", "--verbose", "--include-partial-messages", "--mcp-config", "--model", "gemini-2.5-pro", "--permission-mode", "bypassPermissions", "--dangerously-skip-permissions"} {
		if !strings.Contains(argsStr, want) {
			t.Fatalf("missing arg %q in %s", want, argsStr)
		}
	}

	// Verify live MCP status captured from system/init.
	mcpStatuses, err := w.(MCPInspectableWorker).ListMCPStatus(context.Background())
	if err != nil || len(mcpStatuses) != 1 || mcpStatuses[0]["name"] != "mewhub_web" || mcpStatuses[0]["status"] != "connected" {
		t.Fatalf("unexpected live mcpStatuses: %+v err=%v", mcpStatuses, err)
	}

	// Verify streamed deltas and assistant completion share exact item_id with no duplication.
	mu.Lock()
	defer mu.Unlock()
	var (
		msgDeltaBuf, thinkDeltaBuf       strings.Builder
		msgDeltaIDs, msgCompletedIDs     = map[string]bool{}, map[string]bool{}
		thinkDeltaIDs, thinkCompletedIDs = map[string]bool{}, map[string]bool{}
		sawBash, sawEditDiff, sawRead    bool
		sawMCP, sawAgentSpawn, sawAgDone bool
		sawBashOut, sawBashDone, sawCost bool
	)
	for _, ev := range events {
		switch ev.Type {
		case protocol.EventMessageDelta:
			msgDeltaIDs[ev.ItemID] = true
			msgDeltaBuf.WriteString(firstString(ev.Payload, "delta"))
		case protocol.EventMessageCompleted:
			msgCompletedIDs[ev.ItemID] = true
			if got := firstString(ev.Payload, "text"); got != "Hello Claude!" {
				t.Fatalf("message.completed text = %q, want 'Hello Claude!'", got)
			}
		case protocol.EventReasoningDelta:
			thinkDeltaIDs[ev.ItemID] = true
			thinkDeltaBuf.WriteString(firstString(ev.Payload, "delta"))
		case protocol.EventReasoningCompleted:
			thinkCompletedIDs[ev.ItemID] = true
		case protocol.EventToolStarted:
			switch ev.ItemID {
			case "tu_bash":
				if ev.Payload["kind"] == "shell" && ev.Payload["args_preview"] == "echo hi" {
					sawBash = true
				}
			case "tu_read":
				if ev.Payload["kind"] == "file_read" {
					sawRead = true
				}
			case "tu_mcp":
				if ev.Payload["kind"] == "mcp" {
					sawMCP = true
				}
			}
		case protocol.EventFileDiffUpdated:
			if ev.ItemID == "tu_edit" {
				files, _ := ev.Payload["files"].([]map[string]any)
				if len(files) == 1 && files[0]["path"] == "main.go" && files[0]["additions"] == 2 && files[0]["deletions"] == 1 {
					sawEditDiff = true
				}
			}
		case protocol.EventAgentSpawned:
			if ev.ItemID == "tu_task" && ev.Payload["name"] == "explorer" {
				sawAgentSpawn = true
			}
		case protocol.EventAgentCompleted:
			if ev.ItemID == "tu_task" && strings.Contains(firstString(ev.Payload, "output_preview"), "found 3 files") {
				sawAgDone = true
			}
		case protocol.EventToolOutputDelta:
			if ev.ItemID == "tu_bash" && strings.Contains(firstString(ev.Payload, "delta"), "hi") {
				sawBashOut = true
			}
		case protocol.EventToolCompleted:
			if ev.ItemID == "tu_bash" && ev.Payload["status"] == "completed" {
				sawBashDone = true
			}
		case protocol.EventUsageMetrics:
			if ev.Payload["input_tokens"] == int64(100) && ev.Payload["output_tokens"] == int64(50) && ev.Payload["cached_tokens"] == int64(25) && ev.Payload["total_cost_usd"] == float64(0.042) {
				sawCost = true
			}
		}
	}
	if msgDeltaBuf.String() != "Hello Claude!" || len(msgDeltaIDs) != 1 || len(msgCompletedIDs) != 1 {
		t.Fatalf("message stream mismatch: buf=%q deltaIDs=%v doneIDs=%v", msgDeltaBuf.String(), msgDeltaIDs, msgCompletedIDs)
	}
	for id := range msgDeltaIDs {
		if !msgCompletedIDs[id] {
			t.Fatalf("message.completed itemID %v does not match delta itemID %q", msgCompletedIDs, id)
		}
	}
	if thinkDeltaBuf.String() != "Step 1. Step 2." || len(thinkDeltaIDs) != 1 || len(thinkCompletedIDs) != 1 {
		t.Fatalf("thinking stream mismatch: buf=%q deltaIDs=%v doneIDs=%v", thinkDeltaBuf.String(), thinkDeltaIDs, thinkCompletedIDs)
	}
	if !sawBash || !sawEditDiff || !sawRead || !sawMCP || !sawAgentSpawn || !sawAgDone || !sawBashOut || !sawBashDone || !sawCost {
		t.Fatalf("missing expected events: bash=%v diff=%v read=%v mcp=%v agSpawn=%v agDone=%v out=%v done=%v cost=%v",
			sawBash, sawEditDiff, sawRead, sawMCP, sawAgentSpawn, sawAgDone, sawBashOut, sawBashDone, sawCost)
	}
}

func TestClaudeCodeAskModeApprovalAllowDenyAndAnswers(t *testing.T) {
	mockBin := writeMockClaudeScript(t, `#!/usr/bin/env python3
import json, sys

user_msg = json.loads(sys.stdin.readline())
blocks = user_msg["message"]["content"]
has_img = any(b.get("type") == "image" and b.get("source", {}).get("type") == "base64" for b in blocks)
print(json.dumps({"type": "system", "subtype": "init", "session_id": "claude-ask-1"}), flush=True)

# 1. Bash allow
print(json.dumps({"type": "control_request", "request_id": "req_allow", "request": {"subtype": "can_use_tool", "tool_name": "Bash", "input": {"command": "echo ok"}}}), flush=True)
r1 = json.loads(sys.stdin.readline())["response"]["response"]

# 2. Bash deny
print(json.dumps({"type": "control_request", "request_id": "req_deny", "request": {"subtype": "can_use_tool", "tool_name": "Bash", "input": {"command": "rm -rf /tmp/x"}}}), flush=True)
r2 = json.loads(sys.stdin.readline())["response"]["response"]

# 3. AskUserQuestion
print(json.dumps({"type": "control_request", "request_id": "req_q", "request": {"subtype": "can_use_tool", "tool_name": "AskUserQuestion", "input": {"questions": [{"header": "Env", "question": "Which env?"}]}}}), flush=True)
r3 = json.loads(sys.stdin.readline())["response"]["response"]

summary = f"img={has_img} r1={r1['behavior']} r2={r2['behavior']}:{r2.get('message','')} r3={r3['behavior']}:{r3.get('updatedInput',{}).get('answers',{}).get('Which env?','')}"
print(json.dumps({"type": "assistant", "message": {"content": [{"type": "text", "text": summary}]}}), flush=True)
print(json.dumps({"type": "result", "subtype": "success", "session_id": "claude-ask-1"}), flush=True)
`)

	var (
		mu     sync.Mutex
		events []Event
	)
	aprCh := make(chan ApprovalNotice, 4)

	adapter := &ClaudeCodeAdapter{BinaryPath: mockBin}
	w, err := adapter.StartWorker(context.Background(), LaunchConfig{
		SessionID:       "ses_ask",
		WorkspacePath:   t.TempDir(),
		CodexHome:       t.TempDir(),
		ApprovalPolicy:  "ask",
		ApprovalTimeout: 5 * time.Second,
	}, Callbacks{
		OnEvent: func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
		OnApprovalRequest: func(req ApprovalNotice) {
			aprCh <- req
		},
	})
	if err != nil {
		t.Fatalf("StartWorker: %v", err)
	}
	t.Cleanup(func() { _ = w.Close() })

	if _, err := w.StartTurn(context.Background(), TurnRequest{
		Prompt: "ask test",
		Images: []string{"data:image/png;base64,iVBORw0KGgo="},
	}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	// 1. Allow
	req1 := <-aprCh
	if req1.RPCID != "req_allow" || req1.Kind != "command" {
		t.Fatalf("unexpected req1: %+v", req1)
	}
	if err := w.ResolveApproval(context.Background(), req1.ApprovalID, "allow_once", ""); err != nil {
		t.Fatalf("ResolveApproval allow: %v", err)
	}

	// 2. Deny
	req2 := <-aprCh
	if req2.RPCID != "req_deny" || req2.Kind != "command" {
		t.Fatalf("unexpected req2: %+v", req2)
	}
	if err := w.ResolveApproval(context.Background(), req2.ApprovalID, "deny", "blocked by policy"); err != nil {
		t.Fatalf("ResolveApproval deny: %v", err)
	}

	// 3. AskUserQuestion
	req3 := <-aprCh
	if req3.RPCID != "req_q" || req3.Kind != "user_input" || len(req3.Questions) != 1 {
		t.Fatalf("unexpected req3: %+v", req3)
	}
	if err := w.(InteractiveApprovalWorker).ResolveApprovalWithAnswers(
		context.Background(),
		req3.ApprovalID,
		"allow_once",
		"",
		map[string][]string{"Which env?": {"staging"}},
	); err != nil {
		t.Fatalf("ResolveApprovalWithAnswers: %v", err)
	}

	waitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, ev := range events {
			if ev.Type == protocol.EventMessageCompleted {
				if strings.Contains(firstString(ev.Payload, "text"), "r1=allow") {
					return true
				}
			}
		}
		return false
	}, "ask approval summary message")

	mu.Lock()
	defer mu.Unlock()
	want := "img=True r1=allow r2=deny:blocked by policy r3=allow:staging"
	found := false
	for _, ev := range events {
		if ev.Type == protocol.EventMessageCompleted && firstString(ev.Payload, "text") == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected summary %q, events=%+v", want, events)
	}
}

func TestClaudeCodeAskFallbackOlderCLI(t *testing.T) {
	mockBin := writeMockClaudeScript(t, `#!/usr/bin/env python3
import json, sys
if "--permission-prompt-tool" in sys.argv:
    sys.stderr.write("error: unknown option '--permission-prompt-tool'\n")
    sys.exit(2)
mode = sys.argv[sys.argv.index("--permission-mode") + 1] if "--permission-mode" in sys.argv else ""
print(json.dumps({"type": "system", "subtype": "init", "session_id": "claude-fb-1"}), flush=True)
print(json.dumps({"type": "assistant", "message": {"content": [{"type": "text", "text": "fallback=" + mode}]}}), flush=True)
print(json.dumps({"type": "result", "subtype": "success", "session_id": "claude-fb-1"}), flush=True)
`)

	var (
		mu     sync.Mutex
		events []Event
	)
	adapter := &ClaudeCodeAdapter{BinaryPath: mockBin}
	w, err := adapter.StartWorker(context.Background(), LaunchConfig{
		SessionID:      "ses_fb",
		WorkspacePath:  t.TempDir(),
		CodexHome:      t.TempDir(),
		ApprovalPolicy: "ask",
	}, Callbacks{
		OnEvent: func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("StartWorker: %v", err)
	}
	t.Cleanup(func() { _ = w.Close() })

	if _, err := w.StartTurn(context.Background(), TurnRequest{Prompt: "hello"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, e := range events {
			if e.Type == protocol.EventTurnCompleted {
				return true
			}
		}
		return false
	}, "fallback turn.completed")

	mu.Lock()
	defer mu.Unlock()
	var sawNotice, sawFallbackMsg bool
	for _, e := range events {
		if e.Type == protocol.EventSystemNotice && e.Payload["code"] == "claude_ask_fallback" {
			sawNotice = true
		}
		if e.Type == protocol.EventMessageCompleted && firstString(e.Payload, "text") == "fallback=acceptEdits" {
			sawFallbackMsg = true
		}
		if e.Type == protocol.EventTurnFailed {
			t.Fatalf("fallback must not emit turn.failed: %+v", e)
		}
	}
	if !sawNotice || !sawFallbackMsg {
		t.Fatalf("missing fallback notice/msg: notice=%v msg=%v events=%+v", sawNotice, sawFallbackMsg, events)
	}
}

func TestClaudeCodeResumeAndForkContinuity(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "calls.jsonl")
	mockBin := writeMockClaudeScript(t, fmt.Sprintf(`#!/usr/bin/env python3
import json, sys
args = sys.argv[1:]
with open(%q, "a") as f:
    f.write(json.dumps(args) + "\n")
sid = "claude-sess-fork" if "--fork-session" in args else "claude-sess-1"
print(json.dumps({"type": "system", "subtype": "init", "session_id": sid}), flush=True)
print(json.dumps({"type": "result", "subtype": "success", "session_id": sid}), flush=True)
`, logFile))

	var (
		mu      sync.Mutex
		doneCnt int
	)
	adapter := &ClaudeCodeAdapter{BinaryPath: mockBin}
	w, err := adapter.StartWorker(context.Background(), LaunchConfig{
		SessionID:      "ses_cont",
		WorkspacePath:  t.TempDir(),
		CodexHome:      t.TempDir(),
		ApprovalPolicy: "full_bypass",
	}, Callbacks{
		OnEvent: func(ev Event) {
			if ev.Type == protocol.EventTurnCompleted {
				mu.Lock()
				doneCnt++
				mu.Unlock()
			}
		},
	})
	if err != nil {
		t.Fatalf("StartWorker: %v", err)
	}
	t.Cleanup(func() { _ = w.Close() })

	// First turn must NOT pass --resume for a fresh placeholder thread.
	if _, err := w.StartThread(context.Background()); err != nil {
		t.Fatalf("StartThread: %v", err)
	}
	if _, err := w.StartTurn(context.Background(), TurnRequest{Prompt: "turn 1"}); err != nil {
		t.Fatalf("StartTurn 1: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return doneCnt >= 1
	}, "turn 1 done")

	// Second turn MUST pass --resume claude-sess-1.
	if _, err := w.StartTurn(context.Background(), TurnRequest{Prompt: "turn 2"}); err != nil {
		t.Fatalf("StartTurn 2: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return doneCnt >= 2
	}, "turn 2 done")

	// ForkThread + turn 3 MUST pass --resume claude-sess-1 --fork-session.
	if _, err := w.ForkThread(context.Background(), ""); err != nil {
		t.Fatalf("ForkThread: %v", err)
	}
	if _, err := w.StartTurn(context.Background(), TurnRequest{Prompt: "turn 3"}); err != nil {
		t.Fatalf("StartTurn 3: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return doneCnt >= 3
	}, "turn 3 done")

	// CompactThread runs synchronously via --resume claude-sess-fork.
	if err := w.(CompactableWorker).CompactThread(context.Background()); err != nil {
		t.Fatalf("CompactThread: %v", err)
	}

	raw, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read calls.jsonl: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 mock calls, got %d: %s", len(lines), string(raw))
	}
	if strings.Contains(lines[0], "--resume") {
		t.Fatalf("turn 1 must not pass --resume: %s", lines[0])
	}
	if !strings.Contains(lines[1], `"--resume", "claude-sess-1"`) || strings.Contains(lines[1], "--fork-session") {
		t.Fatalf("turn 2 expected --resume claude-sess-1 without fork: %s", lines[1])
	}
	if !strings.Contains(lines[2], `"--resume", "claude-sess-1", "--fork-session"`) {
		t.Fatalf("turn 3 expected --resume claude-sess-1 --fork-session: %s", lines[2])
	}
	if !strings.Contains(lines[3], `"--resume", "claude-sess-fork"`) || !strings.Contains(lines[3], `"/compact"`) {
		t.Fatalf("compact expected --resume claude-sess-fork /compact: %s", lines[3])
	}
}

func TestClaudeCodeInterruptReviewShellAndErrorResult(t *testing.T) {
	// 1. InterruptTurn kills long-running subprocess cleanly.
	sleepBin := writeMockClaudeScript(t, `#!/usr/bin/env python3
import json, time
print(json.dumps({"type": "system", "subtype": "init", "session_id": "claude-sleep-1"}), flush=True)
time.sleep(30)
`)
	var (
		mu     sync.Mutex
		events []Event
	)
	adapter := &ClaudeCodeAdapter{BinaryPath: sleepBin}
	w, err := adapter.StartWorker(context.Background(), LaunchConfig{
		SessionID:      "ses_int",
		WorkspacePath:  t.TempDir(),
		CodexHome:      t.TempDir(),
		ApprovalPolicy: "full_bypass",
	}, Callbacks{
		OnEvent: func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("StartWorker sleep: %v", err)
	}
	defer w.Close()

	turnID, err := w.StartTurn(context.Background(), TurnRequest{Prompt: "wait forever"})
	if err != nil {
		t.Fatalf("StartTurn sleep: %v", err)
	}
	waitFor(t, 2*time.Second, func() bool { return w.PID() > 0 }, "subprocess pid")

	if err := w.InterruptTurn(context.Background(), turnID); err != nil {
		t.Fatalf("InterruptTurn: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool { return w.PID() == 0 }, "subprocess terminated")

	mu.Lock()
	var sawInterrupted, sawFailed bool
	for _, e := range events {
		if e.Type == protocol.EventTurnInterrupted {
			sawInterrupted = true
		}
		if e.Type == protocol.EventTurnFailed {
			sawFailed = true
		}
	}
	mu.Unlock()
	if !sawInterrupted || sawFailed {
		t.Fatalf("expected turn.interrupted without turn.failed: interrupted=%v failed=%v", sawInterrupted, sawFailed)
	}

	// 2. RunShellCommand scrubs API keys and streams output.
	t.Setenv("OPENAI_API_KEY", "sk-shell-leak")
	if err := w.(ShellWorker).RunShellCommand(context.Background(), "echo shell-ok:$OPENAI_API_KEY", 5000); err != nil {
		t.Fatalf("RunShellCommand: %v", err)
	}
	mu.Lock()
	var sawShellOut bool
	for _, e := range events {
		if e.Type == protocol.EventToolCompleted && strings.Contains(firstString(e.Payload, "output"), "shell-ok:\n") {
			sawShellOut = true
		}
	}
	mu.Unlock()
	if !sawShellOut {
		t.Fatalf("expected scrubbed RunShellCommand output, events=%+v", events)
	}

	// 3. Review uses plan mode & error result emits turn.failed.
	errBin := writeMockClaudeScript(t, `#!/usr/bin/env python3
import json, sys
mode = sys.argv[sys.argv.index("--permission-mode") + 1] if "--permission-mode" in sys.argv else ""
print(json.dumps({"type": "result", "subtype": "error_max_turns", "is_error": True, "result": "boom:" + mode}), flush=True)
`)
	var (
		errMu     sync.Mutex
		errEvents []Event
	)
	w2, err := (&ClaudeCodeAdapter{BinaryPath: errBin}).StartWorker(context.Background(), LaunchConfig{
		SessionID:      "ses_rev",
		WorkspacePath:  t.TempDir(),
		CodexHome:      t.TempDir(),
		ApprovalPolicy: "full_bypass",
	}, Callbacks{
		OnEvent: func(ev Event) {
			errMu.Lock()
			errEvents = append(errEvents, ev)
			errMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("StartWorker errBin: %v", err)
	}
	defer w2.Close()

	if _, err := w2.(ReviewTargetWorker).StartReviewWithTarget(context.Background(), "check security", "main", ""); err != nil {
		t.Fatalf("StartReviewWithTarget: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool {
		errMu.Lock()
		defer errMu.Unlock()
		for _, e := range errEvents {
			if e.Type == protocol.EventTurnFailed && firstString(e.Payload, "error") == "boom:plan" {
				return true
			}
		}
		return false
	}, "turn.failed from review error result")
}

func TestClaudeCodeIgnoresCodexBinary(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "codex-ran")
	fakeCodex := writeMockClaudeScript(t, fmt.Sprintf("#!/bin/sh\ntouch %q\necho 'CODEX_SHOULD_NOT_RUN' >&2\nexit 1\n", marker))
	mockClaude := writeMockClaudeScript(t, `#!/usr/bin/env python3
import json
print(json.dumps({"type": "system", "subtype": "init", "session_id": "cs_no_codex"}), flush=True)
print(json.dumps({"type": "assistant", "message": {"role": "assistant", "content": [{"type": "text", "text": "claude-ok"}]}}), flush=True)
print(json.dumps({"type": "result", "subtype": "success", "is_error": False, "result": "claude-ok"}), flush=True)
`)

	var (
		mu     sync.Mutex
		events []Event
	)
	adapter := &ClaudeCodeAdapter{BinaryPath: mockClaude}
	w, err := adapter.StartWorker(context.Background(), LaunchConfig{
		SessionID:      "ses_ignore_codex",
		WorkspacePath:  t.TempDir(),
		CodexHome:      t.TempDir(),
		CodexBinary:    fakeCodex,
		ApprovalPolicy: "full_bypass",
	}, Callbacks{
		OnEvent: func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("StartWorker: %v", err)
	}
	defer w.Close()

	if _, err := w.StartTurn(context.Background(), TurnRequest{Prompt: "ping"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, e := range events {
			if e.Type == protocol.EventTurnCompleted {
				return true
			}
		}
		return false
	}, "claude turn completed")

	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("expected fake CodexBinary not to be executed, stat err=%v", err)
	}
	mu.Lock()
	var sawText bool
	for _, e := range events {
		if e.Type == protocol.EventMessageCompleted && firstString(e.Payload, "text") == "claude-ok" {
			sawText = true
		}
	}
	mu.Unlock()
	if !sawText {
		t.Fatalf("expected claude-ok message, got events=%+v", events)
	}
}

func TestClaudeCodeInterruptTurnMismatchedIDLeavesActiveTurnOpen(t *testing.T) {
	sleepBin := writeMockClaudeScript(t, `#!/bin/sh
echo '{"type":"system","subtype":"init","session_id":"cs_mismatch"}'
sleep 30
`)
	var (
		mu     sync.Mutex
		events []Event
	)
	w, err := (&ClaudeCodeAdapter{BinaryPath: sleepBin}).StartWorker(context.Background(), LaunchConfig{
		SessionID:      "ses_mismatch",
		WorkspacePath:  t.TempDir(),
		CodexHome:      t.TempDir(),
		ApprovalPolicy: "ask",
	}, Callbacks{
		OnEvent: func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("StartWorker: %v", err)
	}
	defer w.Close()

	cw := w.(*claudeCodeWorker)
	turnID, err := w.StartTurn(context.Background(), TurnRequest{Prompt: "stay alive"})
	if err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	waitFor(t, 2*time.Second, func() bool { return w.PID() > 0 }, "active subprocess pid")

	if err := w.InterruptTurn(context.Background(), "trn_unrelated"); err != nil {
		t.Fatalf("InterruptTurn(unrelated): %v", err)
	}

	cw.mu.Lock()
	active := cw.activeTurn
	cw.mu.Unlock()
	if active == nil || active.turnID != turnID {
		t.Fatalf("expected activeTurn %q untouched, got %+v", turnID, active)
	}
	select {
	case <-active.done:
		t.Fatalf("mismatched InterruptTurn closed active turn done channel")
	default:
	}
	active.stdinMu.Lock()
	stdinOpen := active.stdin != nil
	active.stdinMu.Unlock()
	if !stdinOpen {
		t.Fatalf("mismatched InterruptTurn closed active turn stdin")
	}
	if w.PID() == 0 {
		t.Fatalf("expected active subprocess still running")
	}
	mu.Lock()
	for _, e := range events {
		if e.Type == protocol.EventTurnInterrupted {
			mu.Unlock()
			t.Fatalf("did not expect turn.interrupted for mismatched turnID: %+v", e)
		}
	}
	mu.Unlock()

	if err := w.InterruptTurn(context.Background(), turnID); err != nil {
		t.Fatalf("InterruptTurn(active): %v", err)
	}
	waitFor(t, 3*time.Second, func() bool { return w.PID() == 0 }, "active subprocess terminated")
}

func TestClaudeCodeRunShellCommandTimeoutKillsProcessGroup(t *testing.T) {
	mockBin := writeMockClaudeScript(t, "#!/bin/sh\necho '2.1.76 (Claude Code)'\n")
	w, err := (&ClaudeCodeAdapter{BinaryPath: mockBin}).StartWorker(context.Background(), LaunchConfig{
		SessionID:      "ses_sh_timeout",
		WorkspacePath:  t.TempDir(),
		CodexHome:      t.TempDir(),
		ApprovalPolicy: "full_bypass",
	}, Callbacks{})
	if err != nil {
		t.Fatalf("StartWorker: %v", err)
	}
	defer w.Close()

	start := time.Now()
	err = w.(ShellWorker).RunShellCommand(context.Background(), "sleep 30 & wait", 250)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected timeout error from RunShellCommand")
	}
	if elapsed > 4*time.Second {
		t.Fatalf("RunShellCommand timeout hung for %v (expected < 4s)", elapsed)
	}
}

func TestClaudeCodeAssistantExtraBlocksGetDistinctIDs(t *testing.T) {
	var (
		mu     sync.Mutex
		events []Event
	)
	cw := &claudeCodeWorker{
		cb: Callbacks{
			OnEvent: func(ev Event) {
				mu.Lock()
				events = append(events, ev)
				mu.Unlock()
			},
		},
	}
	state := newClaudeStreamState()
	state.msgSeq = 1
	state.streamedTextThisMsg = true
	state.streamedTextIDs = []string{"msg_t1_1_1"}
	state.streamedThinkMsg = true
	state.streamedThinkIDs = []string{"rsn_t1_1_0"}

	cw.handleAssistantEvent("t1", state, map[string]any{
		"message": map[string]any{
			"content": []any{
				map[string]any{"type": "thinking", "thinking": "first"},
				map[string]any{"type": "text", "text": "alpha"},
				map[string]any{"type": "thinking", "thinking": "second"},
				map[string]any{"type": "text", "text": "beta"},
			},
		},
	})

	mu.Lock()
	defer mu.Unlock()
	var textIDs, thinkIDs []string
	for _, e := range events {
		if e.Type == protocol.EventMessageCompleted {
			textIDs = append(textIDs, e.ItemID)
		}
		if e.Type == protocol.EventReasoningCompleted {
			thinkIDs = append(thinkIDs, e.ItemID)
		}
	}
	if len(textIDs) != 2 || textIDs[0] == textIDs[1] {
		t.Fatalf("expected 2 distinct text itemIDs, got %v", textIDs)
	}
	if len(thinkIDs) != 2 || thinkIDs[0] == thinkIDs[1] {
		t.Fatalf("expected 2 distinct thinking itemIDs, got %v", thinkIDs)
	}
}

func TestClaudeCodeThreadUpdatedAndPerTurnCostDelta(t *testing.T) {
	var (
		mu     sync.Mutex
		events []Event
	)
	cw := &claudeCodeWorker{
		cb: Callbacks{
			OnEvent: func(ev Event) {
				mu.Lock()
				events = append(events, ev)
				mu.Unlock()
			},
		},
	}

	// Emits session.thread_updated once per distinct real session ID.
	cw.recordSessionID("claude_placeholder_1")
	cw.recordSessionID("f7b5719d-e4b1-4d85-b8db-1c7b5b5b4fd4")
	cw.recordSessionID("f7b5719d-e4b1-4d85-b8db-1c7b5b5b4fd4")
	cw.recordSessionID("11111111-2222-3333-4444-555555555555")

	// Per-turn cost delta across 2 resumed turns with cumulative total_cost_usd.
	t1 := &claudeActiveTurn{turnID: "trn_1"}
	cw.handleResultEvent(t1, newClaudeStreamState(), "claude-sonnet-4", map[string]any{
		"session_id":     "11111111-2222-3333-4444-555555555555",
		"total_cost_usd": 0.00054,
		"usage":          map[string]any{"input_tokens": float64(120), "output_tokens": float64(12)},
	})
	t2 := &claudeActiveTurn{turnID: "trn_2"}
	cw.handleResultEvent(t2, newClaudeStreamState(), "claude-sonnet-4", map[string]any{
		"session_id":     "11111111-2222-3333-4444-555555555555",
		"total_cost_usd": 0.00108,
		"usage":          map[string]any{"input_tokens": float64(120), "output_tokens": float64(12)},
	})

	mu.Lock()
	defer mu.Unlock()
	var threadIDs []string
	var turnCosts []float64
	var sources []string
	for _, e := range events {
		if e.Type == "session.thread_updated" {
			threadIDs = append(threadIDs, firstString(e.Payload, "thread_id"))
		}
		if e.Type == protocol.EventUsageMetrics {
			turnCosts = append(turnCosts, float64FromMap(e.Payload, "estimated_usd"))
			sources = append(sources, firstString(e.Payload, "source"))
		}
	}
	if len(threadIDs) != 2 || threadIDs[0] != "f7b5719d-e4b1-4d85-b8db-1c7b5b5b4fd4" || threadIDs[1] != "11111111-2222-3333-4444-555555555555" {
		t.Fatalf("unexpected thread_updated events: %v", threadIDs)
	}
	if len(turnCosts) != 2 || len(sources) != 2 || sources[0] != "claude_code" || sources[1] != "claude_code" {
		t.Fatalf("unexpected usage events: costs=%v sources=%v", turnCosts, sources)
	}
	if diff := turnCosts[0] - 0.00054; diff < -1e-9 || diff > 1e-9 {
		t.Fatalf("turn 1 estimated_usd = %v, want 0.00054", turnCosts[0])
	}
	if diff := turnCosts[1] - 0.00054; diff < -1e-9 || diff > 1e-9 {
		t.Fatalf("turn 2 estimated_usd = %v, want 0.00054 (delta, not cumulative)", turnCosts[1])
	}
}
