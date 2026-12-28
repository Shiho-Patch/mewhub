package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mizaawa/mewhub/server/internal/protocol"
)

func TestOpenCodeCapabilitiesAndBinaryResolution(t *testing.T) {
	home := t.TempDir()
	binDir := filepath.Join(home, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir binDir: %v", err)
	}
	fakeBin := filepath.Join(binDir, "opencode")
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then\n  echo \"opencode v2.6.7\"\n  exit 0\nfi\nexit 0\n"
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake opencode: %v", err)
	}

	resolved := ResolveOpenCodeBinary("", home)
	if resolved != fakeBin {
		t.Fatalf("ResolveOpenCodeBinary = %q, want %q", resolved, fakeBin)
	}
	if ver := DetectOpenCodeVersion(context.Background(), resolved); ver != "2.6.7" {
		t.Fatalf("DetectOpenCodeVersion = %q, want 2.6.7", ver)
	}

	explicitDir := t.TempDir()
	explicitBin := filepath.Join(explicitDir, "my-opencode")
	if err := os.WriteFile(explicitBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write explicit opencode: %v", err)
	}
	if got := ResolveOpenCodeBinary(explicitBin, home); got != explicitBin {
		t.Fatalf("expected explicit bin %q, got %q", explicitBin, got)
	}

	ad := &OpenCodeAdapter{BinaryPath: fakeBin}
	if ad.ID() != EngineOpenCode {
		t.Fatalf("ID = %q, want %q", ad.ID(), EngineOpenCode)
	}
	caps := ad.Capabilities()
	if caps.ID != EngineOpenCode || caps.Name != "OpenCode" || caps.MidTurnSteer ||
		!caps.ThreadFork || !caps.StructuredDiff || !caps.GranularApproval ||
		!caps.MCPNative || !caps.ImageInput || !caps.CostTelemetry || !caps.Available {
		t.Fatalf("unexpected OpenCode capabilities: %+v", caps)
	}
	if caps.ProtocolVersion != opencodeProtocolACP {
		t.Fatalf("ProtocolVersion = %q, want %q", caps.ProtocolVersion, opencodeProtocolACP)
	}

	runAd := &OpenCodeAdapter{BinaryPath: fakeBin, ProtocolMode: "run"}
	if got := runAd.Capabilities().ProtocolVersion; got != opencodeProtocolRunJSONV2 {
		t.Fatalf("run ProtocolVersion = %q, want %q", got, opencodeProtocolRunJSONV2)
	}
}

func TestWriteOpenCodeRuntimeFilesAndPolicies(t *testing.T) {
	codexHome := t.TempDir()
	ocHome := filepath.Join(codexHome, "opencode_home")
	skillRoot := filepath.Join(t.TempDir(), "skills")
	skillSub := filepath.Join(skillRoot, "deploy-check")
	if err := os.MkdirAll(skillSub, 0o755); err != nil {
		t.Fatalf("mkdir skillSub: %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillSub, "SKILL.md"), []byte("# Deploy Check\nRun checks.\n"), 0o644); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}

	cfg := LaunchConfig{
		SessionID:      "sess_1",
		WorkspacePath:  t.TempDir(),
		CodexHome:      codexHome,
		ProxyAddr:      "127.0.0.1:41999",
		ProviderID:     "prov_openai",
		ModelID:        "mewhub_vault/gpt-5.3-codex",
		SessionToken:   "mht_v1_secret",
		ApprovalPolicy: "ask",
		SkillsDirs:     []string{skillRoot},
	}

	cfgPath, err := WriteOpenCodeRuntimeFiles(cfg, ocHome, cfg.ModelID, "ask")
	if err != nil {
		t.Fatalf("WriteOpenCodeRuntimeFiles: %v", err)
	}
	fi, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat opencode.json: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("opencode.json perm = %o, want 0600", fi.Mode().Perm())
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read opencode.json: %v", err)
	}
	body := string(raw)
	if strings.Contains(body, "mht_v1_secret") {
		t.Fatalf("opencode.json must never embed literal session token:\n%s", body)
	}

	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal opencode.json: %v", err)
	}
	if parsed["$schema"] != "https://opencode.ai/config.json" || parsed["update"] != "disable" {
		t.Fatalf("unexpected top-level config fields: %+v", parsed)
	}
	if parsed["model"] != "mewhub_vault/gpt-5.3-codex" {
		t.Fatalf("model = %v, want mewhub_vault/gpt-5.3-codex", parsed["model"])
	}

	providers := parsed["providers"].(map[string]any)
	vault := providers["mewhub_vault"].(map[string]any)
	if vault["package"] != "@opencode/ai/providers/openai-compatible" {
		t.Fatalf("unexpected provider package: %v", vault["package"])
	}
	settings := vault["settings"].(map[string]any)
	if settings["baseURL"] != "http://127.0.0.1:41999/p/prov_openai/v1" ||
		settings["apiKey"] != "{env:MEWHUB_SESSION_TOKEN}" ||
		settings["encoding"] != "none" {
		t.Fatalf("unexpected provider settings: %+v", settings)
	}
	models := vault["models"].(map[string]any)
	if _, ok := models["gpt-5.3-codex"]; !ok {
		t.Fatalf("expected effective model registered in providers.mewhub_vault.models: %+v", models)
	}

	mcp := parsed["mcp"].(map[string]any)["servers"].(map[string]any)
	web := mcp["mewhub_web"].(map[string]any)
	if web["url"] != "http://127.0.0.1:41999/mcp/mewhub_web" {
		t.Fatalf("unexpected mewhub_web url: %v", web["url"])
	}
	hdrs := web["headers"].(map[string]any)
	if hdrs["Authorization"] != "Bearer {env:MEWHUB_SESSION_TOKEN}" {
		t.Fatalf("unexpected mewhub_web Authorization header: %v", hdrs["Authorization"])
	}

	if _, err := os.Stat(filepath.Join(ocHome, "config", "opencode", "AGENTS.md")); err != nil {
		t.Fatalf("expected AGENTS.md created: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ocHome, "config", "opencode", "commands", "deploy-check.md")); err != nil {
		t.Fatalf("expected copied skill command deploy-check.md: %v", err)
	}

	for _, tc := range []struct {
		policy     string
		wantEdit   string
		wantShell  string
	}{
		{"full_bypass", "allow", "allow"},
		{"plan", "deny", "deny"},
		{"sandbox_auto", "allow", "ask"},
		{"ask", "ask", "ask"},
	} {
		perms := BuildOpenCodePermissions(tc.policy)
		got := map[string]string{}
		for _, p := range perms {
			got[p["action"].(string)] = p["effect"].(string)
		}
		if got["edit"] != tc.wantEdit || got["shell"] != tc.wantShell {
			t.Fatalf("policy %q => edit=%q shell=%q, want edit=%q shell=%q", tc.policy, got["edit"], got["shell"], tc.wantEdit, tc.wantShell)
		}
	}
}

func TestBuildOpenCodeSubprocessEnvZeroLeakAndIsolation(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-openai-leak")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-leak")
	t.Setenv("GEMINI_API_KEY", "gem-leak")
	t.Setenv("GOOGLE_API_KEY", "goog-leak")
	t.Setenv("OPENCODE_API_KEY", "oc-leak")
	t.Setenv("OPENCODE_CUSTOM_AUTH_TOKEN", "oc-custom-leak")
	t.Setenv("OPENCODE_CONFIG", "/bad/path.json")
	t.Setenv("XDG_CONFIG_HOME", "/bad/xdg")
	t.Setenv("XDG_STATE_HOME", "/bad/state")

	ocHome := filepath.Join(t.TempDir(), "opencode_home")
	stateDir := filepath.Join(ocHome, "state", "sess_42")
	envList := BuildOpenCodeSubprocessEnv(LaunchConfig{SessionToken: "mht_v1_clean"}, ocHome, stateDir)
	envMap := map[string]string{}
	for _, kv := range envList {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			envMap[k] = v
		}
	}

	for _, forbidden := range []string{
		"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY",
		"OPENCODE_API_KEY", "OPENCODE_CUSTOM_AUTH_TOKEN", "OPENCODE_CONFIG",
	} {
		if v, exists := envMap[forbidden]; exists {
			t.Fatalf("forbidden env key leaked: %s=%q", forbidden, v)
		}
	}
	if envMap["MEWHUB_SESSION_TOKEN"] != "mht_v1_clean" {
		t.Fatalf("MEWHUB_SESSION_TOKEN = %q", envMap["MEWHUB_SESSION_TOKEN"])
	}
	if envMap["XDG_CONFIG_HOME"] != filepath.Join(ocHome, "config") ||
		envMap["XDG_DATA_HOME"] != filepath.Join(ocHome, "data") ||
		envMap["XDG_STATE_HOME"] != stateDir ||
		envMap["XDG_CACHE_HOME"] != filepath.Join(ocHome, "cache") {
		t.Fatalf("unexpected XDG dirs: %+v", envMap)
	}
	if envMap["NO_PROXY"] != "127.0.0.1,localhost,::1,*.mewhub.internal" {
		t.Fatalf("unexpected NO_PROXY = %q", envMap["NO_PROXY"])
	}
}

func TestOpenCodeACPMockLifecycleApprovalAndDiffs(t *testing.T) {
	binDir := t.TempDir()
	mockBin := filepath.Join(binDir, "opencode")
	// Fake ACP server using python3 for clean JSON-RPC stdio handling.
	script := `#!/usr/bin/env python3
import json, sys

if len(sys.argv) > 1 and sys.argv[1] == "--version":
    print("opencode v2.6.7")
    sys.exit(0)

sid = "ses_mock_acp_001"
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    m = msg.get("method")
    mid = msg.get("id")
    if m == "initialize":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"protocolVersion":1,"agentInfo":{"name":"OpenCode","version":"2.6.7"}}}), flush=True)
    elif m == "session/new":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"sessionId":sid}}), flush=True)
    elif m == "session/load":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"sessionId":msg["params"]["sessionId"]}}), flush=True)
    elif m == "session/fork":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"sessionId":"ses_mock_fork_002"}}), flush=True)
    elif m == "session/set_config_option":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{}}), flush=True)
    elif m == "session/prompt":
        print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":sid,"update":{"sessionUpdate":"agent_thought_chunk","messageId":"rsn_1","content":{"type":"text","text":"Checking file..."}}}}), flush=True)
        print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":sid,"update":{"sessionUpdate":"tool_call","toolCallId":"call_1","name":"edit","title":"edit","kind":"edit","status":"pending","rawInput":{}}}}), flush=True)
        print(json.dumps({"jsonrpc":"2.0","id":99,"method":"session/request_permission","params":{"sessionId":sid,"toolCall":{"toolCallId":"call_1","name":"edit","title":"foo.go","kind":"edit","status":"pending","rawInput":{"path":"foo.go","oldString":"a","newString":"b"},"content":[{"type":"diff","path":"foo.go","oldText":"a\n","newText":"b\n"}]},"options":[{"optionId":"once","kind":"allow_once","name":"Allow once"},{"optionId":"reject","kind":"reject_once","name":"Reject"}]}}), flush=True)
        perm_line = sys.stdin.readline()
        perm = json.loads(perm_line)
        selected = perm.get("result", {}).get("outcome", {}).get("optionId", "")
        print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":sid,"update":{"sessionUpdate":"tool_call_update","toolCallId":"call_1","status":"completed","content":[{"type":"content","content":{"type":"text","text":"Edited via " + selected}}]}}}), flush=True)
        print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":sid,"update":{"sessionUpdate":"agent_message_chunk","messageId":"msg_1","content":{"type":"text","text":"All set!"}}}}), flush=True)
        print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":sid,"update":{"sessionUpdate":"usage_update","used":42,"size":200000,"cost":{"amount":0.012,"currency":"USD"}}}}), flush=True)
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"stopReason":"end_turn","usage":{"inputTokens":30,"outputTokens":12,"totalTokens":42}}}), flush=True)
`
	if err := os.WriteFile(mockBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write mock ACP script: %v", err)
	}

	var mu sync.Mutex
	var events []Event
	var gotApproval ApprovalNotice
	doneCh := make(chan struct{}, 1)

	ad := &OpenCodeAdapter{BinaryPath: mockBin}
	w, err := ad.StartWorker(context.Background(), LaunchConfig{
		SessionID:       "s_acp",
		WorkspacePath:   t.TempDir(),
		CodexHome:       t.TempDir(),
		ProxyAddr:       "127.0.0.1:41999",
		ProviderID:      "p1",
		ModelID:         "gpt-5.3-codex",
		SessionToken:    "mht_v1_tok",
		ApprovalPolicy:  "ask",
		ApprovalTimeout: 10 * time.Second,
	}, Callbacks{
		OnEvent: func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
			if ev.Type == protocol.EventTurnCompleted || ev.Type == protocol.EventTurnFailed {
				select {
				case doneCh <- struct{}{}:
				default:
				}
			}
		},
		OnApprovalRequest: func(req ApprovalNotice) {
			mu.Lock()
			gotApproval = req
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("StartWorker: %v", err)
	}
	defer w.Close()

	if _, err := w.StartThread(context.Background()); err != nil {
		t.Fatalf("StartThread: %v", err)
	}
	if _, err := w.StartTurn(context.Background(), TurnRequest{Prompt: "edit foo.go"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	// Wait for approval request and resolve it.
	apprDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(apprDeadline) {
		mu.Lock()
		aid := gotApproval.ApprovalID
		mu.Unlock()
		if aid != "" {
			if err := w.ResolveApproval(context.Background(), aid, "allow_once", ""); err != nil {
				t.Fatalf("ResolveApproval: %v", err)
			}
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for ACP turn completion")
	}

	mu.Lock()
	evSnapshot := append([]Event(nil), events...)
	mu.Unlock()

	var sawThread, sawDiff, sawToolDone, sawMsgDelta, sawMsgDone, sawUsage, sawComplete bool
	for _, ev := range evSnapshot {
		switch ev.Type {
		case "session.thread_updated":
			if ev.Payload["thread_id"] == "ses_mock_acp_001" {
				sawThread = true
			}
		case protocol.EventFileDiffUpdated:
			sawDiff = true
		case protocol.EventToolCompleted:
			if strings.Contains(ev.Payload["output"].(string), "once") {
				sawToolDone = true
			}
		case protocol.EventMessageDelta:
			sawMsgDelta = true
		case protocol.EventMessageCompleted:
			if ev.Payload["text"] == "All set!" {
				sawMsgDone = true
			}
		case protocol.EventUsageMetrics:
			if ev.Payload["source"] == "opencode" && ev.Payload["input_tokens"] == int64(30) {
				sawUsage = true
			}
		case protocol.EventTurnCompleted:
			sawComplete = true
		}
	}
	if !sawThread || !sawDiff || !sawToolDone || !sawMsgDelta || !sawMsgDone || !sawUsage || !sawComplete {
		t.Fatalf("missing expected ACP events: thread=%v diff=%v toolDone=%v msgDelta=%v msgDone=%v usage=%v complete=%v\nevents=%+v",
			sawThread, sawDiff, sawToolDone, sawMsgDelta, sawMsgDone, sawUsage, sawComplete, evSnapshot)
	}

	// Test ForkThread over active ACP client.
	forkedID, err := w.ForkThread(context.Background(), "ses_mock_acp_001")
	if err != nil || forkedID != "ses_mock_fork_002" {
		t.Fatalf("ForkThread = %q, %v; want ses_mock_fork_002", forkedID, err)
	}

	// Test MCPInspectableWorker and ShellWorker.
	mcps, err := w.(MCPInspectableWorker).ListMCPStatus(context.Background())
	if err != nil || len(mcps) == 0 || mcps[0]["name"] != "mewhub_web" {
		t.Fatalf("ListMCPStatus = %+v, %v", mcps, err)
	}
	if err := w.(MCPInspectableWorker).ReloadMCPServers(context.Background()); err != nil {
		t.Fatalf("ReloadMCPServers: %v", err)
	}
	if err := w.(ShellWorker).RunShellCommand(context.Background(), "echo ok", 5000); err != nil {
		t.Fatalf("RunShellCommand: %v", err)
	}
}

func TestOpenCodeRunJSONExitZeroWithoutStepFinishCompletes(t *testing.T) {
	binDir := t.TempDir()
	mockBin := filepath.Join(binDir, "opencode")
	// Emits step_start, tool_use (with metadata.files patch), and text — then exits 0 WITHOUT step_finish!
	script := `#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "opencode v2.6.7"
  exit 0
fi
cat <<'JSONL'
{"type":"step_start","sessionID":"ses_run_001","part":{"id":"p0","sessionID":"ses_run_001","type":"step-start"}}
{"type":"tool_use","sessionID":"ses_run_001","part":{"id":"call_e1","tool":"edit","state":{"status":"completed","input":{"path":"a.txt","oldString":"old","newString":"new"},"output":"Edited a.txt","metadata":{"metadata":{"files":[{"file":"a.txt","patch":"--- a.txt\n+++ a.txt\n@@ -1 +1 @@\n-old\n+new\n","status":"modified","additions":1,"deletions":1}]}}}}}
{"type":"text","sessionID":"ses_run_001","part":{"id":"p1","type":"text","text":"Done without step_finish!"}}
JSONL
exit 0
`
	if err := os.WriteFile(mockBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write mock run script: %v", err)
	}

	var mu sync.Mutex
	var events []Event
	doneCh := make(chan struct{}, 1)
	ad := &OpenCodeAdapter{BinaryPath: mockBin, ProtocolMode: "run"}
	w, err := ad.StartWorker(context.Background(), LaunchConfig{
		SessionID:      "s_run",
		WorkspacePath:  t.TempDir(),
		CodexHome:      t.TempDir(),
		ProxyAddr:      "127.0.0.1:41999",
		ProviderID:     "p1",
		ModelID:        "gpt-5.3-codex",
		SessionToken:   "mht_v1_tok",
		ApprovalPolicy: "full_bypass",
	}, Callbacks{
		OnEvent: func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
			if ev.Type == protocol.EventTurnCompleted || ev.Type == protocol.EventTurnFailed {
				select {
				case doneCh <- struct{}{}:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("StartWorker: %v", err)
	}
	defer w.Close()

	if _, err := w.StartTurn(context.Background(), TurnRequest{Prompt: "edit a.txt"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for run-json turn completion")
	}

	mu.Lock()
	defer mu.Unlock()
	var sawThread, sawDiff, sawText, sawCompleted bool
	for _, ev := range events {
		switch ev.Type {
		case "session.thread_updated":
			if ev.Payload["thread_id"] == "ses_run_001" {
				sawThread = true
			}
		case protocol.EventFileDiffUpdated:
			sawDiff = true
		case protocol.EventMessageCompleted:
			if ev.Payload["text"] == "Done without step_finish!" {
				sawText = true
			}
		case protocol.EventTurnCompleted:
			sawCompleted = true
		case protocol.EventTurnFailed:
			t.Fatalf("unexpected EventTurnFailed: %+v", ev.Payload)
		}
	}
	if !sawThread || !sawDiff || !sawText || !sawCompleted {
		t.Fatalf("missing run-json events: thread=%v diff=%v text=%v completed=%v", sawThread, sawDiff, sawText, sawCompleted)
	}
}

func TestOpenCodeRealBinarySmokeIfPresent(t *testing.T) {
	realBin := "/tmp/opencode-probe/node_modules/.bin/opencode"
	if _, err := os.Stat(realBin); err != nil {
		t.Skip("real @opencode/cli probe binary not present")
	}

	var authMu sync.Mutex
	var authHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authMu.Lock()
		authHeader = r.Header.Get("Authorization")
		authMu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/mcp/") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-03-26","capabilities":{},"serverInfo":{"name":"mewhub_web","version":"1.0"}}}`))
			return
		}
		if strings.Contains(r.URL.Path, "chat/completions") {
			w.Header().Set("Content-Type", "text/event-stream")
			fl, _ := w.(http.Flusher)
			_, _ = w.Write([]byte(`data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"delta":{"role":"assistant","content":"Hello from real OpenCode!"},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":4,"total_tokens":12}}` + "\n\ndata: [DONE]\n\n"))
			if fl != nil {
				fl.Flush()
			}
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	proxyAddr := strings.TrimPrefix(srv.URL, "http://")
	for _, mode := range []string{"acp", "run"} {
		t.Run(mode, func(t *testing.T) {
			var mu sync.Mutex
			var events []Event
			doneCh := make(chan string, 1)
			ad := &OpenCodeAdapter{BinaryPath: realBin, ProtocolMode: mode}
			w, err := ad.StartWorker(context.Background(), LaunchConfig{
				SessionID:      "sess_real_" + mode,
				WorkspacePath:  t.TempDir(),
				CodexHome:      t.TempDir(),
				ProxyAddr:      proxyAddr,
				ProviderID:     "testprov",
				ModelID:        "gpt-4o-mini",
				SessionToken:   "mht_v1_real_" + mode,
				ApprovalPolicy: "full_bypass",
			}, Callbacks{
				OnEvent: func(ev Event) {
					mu.Lock()
					events = append(events, ev)
					mu.Unlock()
					if ev.Type == protocol.EventTurnCompleted || ev.Type == protocol.EventTurnFailed {
						select {
						case doneCh <- ev.Type:
						default:
						}
					}
				},
			})
			if err != nil {
				t.Fatalf("StartWorker(%s): %v", mode, err)
			}
			defer w.Close()

			if _, err := w.StartTurn(context.Background(), TurnRequest{Prompt: "say hi"}); err != nil {
				t.Fatalf("StartTurn(%s): %v", mode, err)
			}
			select {
			case term := <-doneCh:
				if term != protocol.EventTurnCompleted {
					mu.Lock()
					defer mu.Unlock()
					t.Fatalf("expected completed, got %s events=%+v", term, events)
				}
			case <-time.After(25 * time.Second):
				t.Fatalf("timed out waiting for real opencode (%s) turn completion", mode)
			}
			authMu.Lock()
			gotAuth := authHeader
			authMu.Unlock()
			if gotAuth != "Bearer mht_v1_real_"+mode {
				t.Fatalf("expected vault auth header Bearer mht_v1_real_%s, got %q", mode, gotAuth)
			}
			mu.Lock()
			defer mu.Unlock()
			var sawRealSID, sawText bool
			for _, ev := range events {
				if ev.Type == "session.thread_updated" && strings.HasPrefix(ev.Payload["thread_id"].(string), "ses_") {
					sawRealSID = true
				}
				if ev.Type == protocol.EventMessageCompleted && strings.Contains(ev.Payload["text"].(string), "Hello from real OpenCode!") {
					sawText = true
				}
			}
			if !sawRealSID || !sawText {
				t.Fatalf("mode=%s missing realSID=%v or text=%v; events=%+v", mode, sawRealSID, sawText, events)
			}
		})
	}
}

func TestOpenCodeTurnSurvivesCanceledRequestContext(t *testing.T) {
	for _, mode := range []string{"acp", "run_json"} {
		t.Run(mode, func(t *testing.T) {
			binDir := t.TempDir()
			mockBin := filepath.Join(binDir, "opencode")
			var script string
			if mode == "acp" {
				script = `#!/usr/bin/env python3
import json, sys, time
if len(sys.argv) > 1 and sys.argv[1] == "--version":
    print("opencode v2.6.7")
    sys.exit(0)
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    m = msg.get("method")
    mid = msg.get("id")
    if m == "initialize":
        time.sleep(0.15)
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"protocolVersion":1}}), flush=True)
    elif m == "session/new":
        time.sleep(0.1)
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"sessionId":"ses_ctx_acp"}}), flush=True)
    elif m == "session/set_config_option":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{}}), flush=True)
    elif m == "session/prompt":
        print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_ctx_acp","update":{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"survived cancel"}}}}), flush=True)
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"stopReason":"end_turn"}}), flush=True)
`
			} else {
				script = `#!/usr/bin/env python3
import json, sys, time
if len(sys.argv) > 1 and sys.argv[1] == "--version":
    print("opencode v2.6.7")
    sys.exit(0)
time.sleep(0.2)
print(json.dumps({"type":"text","sessionID":"ses_ctx_run","part":{"text":"survived cancel"}}), flush=True)
print(json.dumps({"type":"step_finish","sessionID":"ses_ctx_run","part":{"reason":"stop"}}), flush=True)
`
			}
			if err := os.WriteFile(mockBin, []byte(script), 0o755); err != nil {
				t.Fatalf("write mock opencode: %v", err)
			}

			var mu sync.Mutex
			var events []Event
			doneCh := make(chan string, 1)
			ad := &OpenCodeAdapter{
				BinaryPath:   mockBin,
				ProtocolMode: "acp",
			}
			if mode == "run_json" {
				ad.ProtocolMode = "run"
			}
			w, err := ad.StartWorker(context.Background(), LaunchConfig{
				SessionID:       "s_ctx_" + mode,
				WorkspacePath:   t.TempDir(),
				CodexHome:       t.TempDir(),
				ProxyAddr:       "127.0.0.1:41999",
				ProviderID:      "p1",
				ModelID:         "gpt-5.3-codex",
				SessionToken:    "mht_v1_ctx",
				ApprovalPolicy:  "full_bypass",
				ApprovalTimeout: 5 * time.Second,
			}, Callbacks{
				OnEvent: func(ev Event) {
					mu.Lock()
					events = append(events, ev)
					mu.Unlock()
					if ev.Type == protocol.EventTurnCompleted || ev.Type == protocol.EventTurnFailed {
						select {
						case doneCh <- ev.Type:
						default:
						}
					}
				},
			})
			if err != nil {
				t.Fatalf("StartWorker: %v", err)
			}
			defer w.Close()

			reqCtx, reqCancel := context.WithCancel(context.Background())
			if _, err := w.StartTurn(reqCtx, TurnRequest{Prompt: "hello"}); err != nil {
				reqCancel()
				t.Fatalf("StartTurn: %v", err)
			}
			// Simulate HTTP handler returning 202 Accepted and canceling r.Context() immediately.
			reqCancel()

			select {
			case term := <-doneCh:
				if term != protocol.EventTurnCompleted {
					mu.Lock()
					defer mu.Unlock()
					t.Fatalf("expected turn.completed after caller ctx cancel, got %s events=%+v", term, events)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("timed out waiting for %s turn completion after caller ctx cancel", mode)
			}
		})
	}
}

