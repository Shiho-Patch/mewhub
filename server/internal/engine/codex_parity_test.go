package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mizaawa/mewhub/server/internal/protocol"
)

func TestCodex0180ProtocolParityRPCs(t *testing.T) {
	codexHome := t.TempDir()
	skillDir := filepath.Join(codexHome, "skills", "security-audit")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("mkdir skill: %v", err)
	}
	skillPath := filepath.Join(skillDir, "SKILL.md")
	if err := os.WriteFile(skillPath, []byte("# Security Audit\n"), 0o644); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}
	logFile := filepath.Join(t.TempDir(), "rpc-log.jsonl")
	fakeBin := filepath.Join(t.TempDir(), "fake-codex-0180")
	script := `#!/usr/bin/env python3
import sys, json

log_path = ` + `"` + logFile + `"` + `
turn_n = 0

def log(obj):
    with open(log_path, "a") as f:
        f.write(json.dumps(obj) + "\n")

for raw in sys.stdin:
    raw = raw.strip()
    if not raw:
        continue
    msg = json.loads(raw)
    log(msg)
    m = msg.get("method")
    rid = msg.get("id")
    params = msg.get("params") or {}
    if m == "initialize":
        print(json.dumps({"jsonrpc":"2.0","id":rid,"result":{"serverInfo":{"name":"fake-codex-0.180"}}}), flush=True)
    elif m == "thread/start":
        print(json.dumps({"jsonrpc":"2.0","id":rid,"result":{"thread":{"id":"thr_p1"}}}), flush=True)
    elif m == "thread/compact/start":
        print(json.dumps({"jsonrpc":"2.0","id":rid,"error":{"code":-32601,"message":"method not found"}}), flush=True)
    elif m == "thread/compact":
        print(json.dumps({"jsonrpc":"2.0","id":rid,"result":{"ok":True}}), flush=True)
    elif m == "review/start":
        if "instructions" in params:
            print(json.dumps({"jsonrpc":"2.0","id":rid,"error":{"code":-32602,"message":"unexpected instructions"}}), flush=True)
            continue
        tgt = params.get("target") or {}
        print(json.dumps({"jsonrpc":"2.0","id":rid,"result":{"turn":{"id":"trn_rev_"+tgt.get("type","none")}}}), flush=True)
    elif m == "turn/start":
        turn_n += 1
        print(json.dumps({"jsonrpc":"2.0","id":rid,"result":{"turn":{"id":f"trn_{turn_n}"}}}), flush=True)
    elif m == "turn/steer":
        if "expectedTurnId" in params:
            print(json.dumps({"jsonrpc":"2.0","id":rid,"error":{"code":-32602,"message":"old binary expects turnId"}}), flush=True)
        elif "turnId" in params:
            print(json.dumps({"jsonrpc":"2.0","id":rid,"result":{"ok":True}}), flush=True)
    elif m == "thread/revert":
        print(json.dumps({"jsonrpc":"2.0","id":rid,"result":{"ok":True}}), flush=True)
    elif m == "thread/shellCommand":
        print(json.dumps({"jsonrpc":"2.0","id":rid,"result":{"ok":True}}), flush=True)
    elif m == "mcpServerStatus/list":
        print(json.dumps({"jsonrpc":"2.0","id":rid,"result":{"data":[{"name":"github","authStatus":"authenticated","tools":{"search_code":{}}}]}}), flush=True)
    elif m == "config/mcpServer/reload":
        print(json.dumps({"jsonrpc":"2.0","id":rid,"result":{"ok":True}}), flush=True)
    elif m == "thread/backgroundTerminals/list":
        print(json.dumps({"jsonrpc":"2.0","id":rid,"result":{"data":[{"processId":"proc_1","command":"npm run dev","osPid":4242}]}}), flush=True)
    elif m == "thread/backgroundTerminals/terminate":
        print(json.dumps({"jsonrpc":"2.0","id":rid,"result":{"ok":True}}), flush=True)
    elif m == "thread/backgroundTerminals/clean":
        print(json.dumps({"jsonrpc":"2.0","id":rid,"result":{"ok":True}}), flush=True)
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake codex: %v", err)
	}

	wsDir := t.TempDir()
	var mu sync.Mutex
	var events []Event
	ad := &CodexAppServerAdapter{DefaultBinaryPath: fakeBin}
	w, err := ad.StartWorker(context.Background(), LaunchConfig{
		SessionID:        "ses_parity",
		WorkspacePath:    wsDir,
		CodexHome:        codexHome,
		ModelID:          "gpt-5.3-codex",
		ReasoningEffort:  "ultra",
		ApprovalPolicy:   "ask",
		SandboxNetwork:   true,
		IdleSleepTimeout: 30 * time.Second,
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

	if _, err := w.StartThread(context.Background()); err != nil {
		t.Fatalf("StartThread: %v", err)
	}

	// CompactThread falls back from thread/compact/start -> thread/compact on -32601.
	if err := w.(CompactableWorker).CompactThread(context.Background()); err != nil {
		t.Fatalf("CompactThread fallback: %v", err)
	}

	// StartReviewWithTarget priority: commit > baseBranch > custom > uncommittedChanges.
	rtw := w.(ReviewTargetWorker)
	if id, err := rtw.StartReviewWithTarget(context.Background(), "inst", "main", "abc123"); err != nil || id != "trn_rev_commit" {
		t.Fatalf("commit review = (%q, %v)", id, err)
	}
	if id, err := rtw.StartReviewWithTarget(context.Background(), "inst", "main", ""); err != nil || id != "trn_rev_baseBranch" {
		t.Fatalf("branch review = (%q, %v)", id, err)
	}
	if id, err := rtw.StartReviewWithTarget(context.Background(), "inst", "", ""); err != nil || id != "trn_rev_custom" {
		t.Fatalf("custom review = (%q, %v)", id, err)
	}
	if id, err := rtw.StartReviewWithTarget(context.Background(), "", "", ""); err != nil || id != "trn_rev_uncommittedChanges" {
		t.Fatalf("uncommitted review = (%q, %v)", id, err)
	}

	// Turn 1: plan mode + mixed images (url, data URI, local path) + $skill detection/dedup.
	if _, err := w.StartTurn(context.Background(), TurnRequest{
		Prompt:         "$security-audit check auth and repeat $security-audit plus $missing-skill",
		Images:         []string{"https://example.com/a.png", "data:image/png;base64,AA==", "/tmp/local.png"},
		ApprovalPolicy: "plan",
	}); err != nil {
		t.Fatalf("StartTurn plan: %v", err)
	}

	// Turn 2: leave plan mode -> collaborationMode mode=default + readOnly sandboxPolicy (ask mode).
	if _, err := w.StartTurn(context.Background(), TurnRequest{
		Prompt:         "apply fix",
		ApprovalPolicy: "ask",
	}); err != nil {
		t.Fatalf("StartTurn default: %v", err)
	}

	// Turn 3: full_bypass -> dangerFullAccess, no collaborationMode.
	if _, err := w.StartTurn(context.Background(), TurnRequest{
		Prompt:         "run all",
		ApprovalPolicy: "full_bypass",
	}); err != nil {
		t.Fatalf("StartTurn full_bypass: %v", err)
	}

	// Turn 4: sandbox_auto -> workspaceWrite, no collaborationMode.
	if _, err := w.StartTurn(context.Background(), TurnRequest{
		Prompt:         "auto edit",
		ApprovalPolicy: "sandbox_auto",
	}); err != nil {
		t.Fatalf("StartTurn sandbox_auto: %v", err)
	}

	// SteerTurn falls back from expectedTurnId -> turnId on -32602.
	if err := w.SteerTurn(context.Background(), "", "focus"); err != nil {
		t.Fatalf("SteerTurn fallback: %v", err)
	}

	// RevertThread defaults to latest recorded turn (trn_4) and emits thread_reverted notice.
	if err := w.(RevertibleWorker).RevertThread(context.Background(), ""); err != nil {
		t.Fatalf("RevertThread: %v", err)
	}

	// Shell, MCP, and background terminal RPCs.
	if err := w.(ShellWorker).RunShellCommand(context.Background(), "ls -la", 5000); err != nil {
		t.Fatalf("RunShellCommand: %v", err)
	}
	mcps, err := w.(MCPInspectableWorker).ListMCPStatus(context.Background())
	if err != nil || len(mcps) != 1 || mcps[0]["name"] != "github" {
		t.Fatalf("ListMCPStatus = (%+v, %v)", mcps, err)
	}
	if err := w.(MCPInspectableWorker).ReloadMCPServers(context.Background()); err != nil {
		t.Fatalf("ReloadMCPServers: %v", err)
	}
	bt := w.(BackgroundTerminalWorker)
	terms, err := bt.ListBackgroundTerminals(context.Background())
	if err != nil || len(terms) != 1 || terms[0]["processId"] != "proc_1" {
		t.Fatalf("ListBackgroundTerminals = (%+v, %v)", terms, err)
	}
	if err := bt.TerminateBackgroundTerminal(context.Background(), "proc_1"); err != nil {
		t.Fatalf("TerminateBackgroundTerminal: %v", err)
	}
	if err := bt.CleanBackgroundTerminals(context.Background()); err != nil {
		t.Fatalf("CleanBackgroundTerminals: %v", err)
	}

	rawLog, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read rpc log: %v", err)
	}
	var calls []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(rawLog)), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err == nil {
			calls = append(calls, m)
		}
	}

	var threadStartCall map[string]any
	var turnCalls []map[string]any
	var sawCompactStart, sawCompactLegacy, sawSteerExpected, sawSteerLegacy, sawRevert bool
	var sawShell, sawMCPList, sawMCPReload, sawBGList, sawBGTerm, sawBGClean bool
	for _, c := range calls {
		method, _ := c["method"].(string)
		params, _ := c["params"].(map[string]any)
		switch method {
		case "thread/start":
			threadStartCall = params
		case "thread/compact/start":
			sawCompactStart = true
		case "thread/compact":
			sawCompactLegacy = true
		case "turn/start":
			turnCalls = append(turnCalls, params)
		case "turn/steer":
			if _, ok := params["expectedTurnId"]; ok {
				sawSteerExpected = true
			}
			if _, ok := params["turnId"]; ok {
				sawSteerLegacy = true
			}
		case "thread/revert":
			if params["beforeTurnId"] == "trn_4" {
				sawRevert = true
			}
		case "thread/shellCommand":
			if params["command"] == "ls -la" && params["timeoutMs"] == float64(5000) {
				sawShell = true
			}
		case "mcpServerStatus/list":
			sawMCPList = true
		case "config/mcpServer/reload":
			sawMCPReload = true
		case "thread/backgroundTerminals/list":
			sawBGList = true
		case "thread/backgroundTerminals/terminate":
			if params["processId"] == "proc_1" {
				sawBGTerm = true
			}
		case "thread/backgroundTerminals/clean":
			sawBGClean = true
		}
	}
	if !sawCompactStart || !sawCompactLegacy || !sawSteerExpected || !sawSteerLegacy || !sawRevert ||
		!sawShell || !sawMCPList || !sawMCPReload || !sawBGList || !sawBGTerm || !sawBGClean {
		t.Fatalf("missing expected RPC calls: compact=(%v,%v) steer=(%v,%v) revert=%v shell=%v mcp=(%v,%v) bg=(%v,%v,%v)",
			sawCompactStart, sawCompactLegacy, sawSteerExpected, sawSteerLegacy, sawRevert,
			sawShell, sawMCPList, sawMCPReload, sawBGList, sawBGTerm, sawBGClean)
	}
	if threadStartCall == nil || threadStartCall["approvalsReviewer"] != "user" {
		t.Fatalf("expected thread/start approvalsReviewer=user, got %#v", threadStartCall)
	}
	if len(turnCalls) != 4 {
		t.Fatalf("expected 4 turn/start calls, got %d", len(turnCalls))
	}
	for i, tc := range turnCalls {
		if tc["approvalsReviewer"] != "user" {
			t.Fatalf("turn %d expected approvalsReviewer=user, got %#v", i+1, tc)
		}
	}

	// Verify Turn 1 input (image, image, localImage, single deduplicated skill), sandboxPolicy, collaborationMode.
	in1, _ := turnCalls[0]["input"].([]any)
	if len(in1) != 5 {
		t.Fatalf("turn 1 expected 5 input items, got %d: %#v", len(in1), in1)
	}
	if in1[1].(map[string]any)["type"] != "image" || in1[2].(map[string]any)["type"] != "image" ||
		in1[3].(map[string]any)["type"] != "localImage" || in1[3].(map[string]any)["path"] != "/tmp/local.png" {
		t.Fatalf("unexpected image input mapping: %#v", in1)
	}
	sk := in1[4].(map[string]any)
	if sk["type"] != "skill" || sk["name"] != "security-audit" || sk["path"] != skillPath {
		t.Fatalf("unexpected skill item: %#v", sk)
	}
	cm1 := turnCalls[0]["collaborationMode"].(map[string]any)
	st1 := cm1["settings"].(map[string]any)
	if cm1["mode"] != "plan" || st1["reasoning_effort"] != "ultra" || st1["model"] != "gpt-5.3-codex" {
		t.Fatalf("unexpected plan collaborationMode: %#v", cm1)
	}
	if _, hasDevInst := st1["developer_instructions"]; !hasDevInst {
		t.Fatalf("collaborationMode settings missing developer_instructions key: %#v", st1)
	}
	sp1 := turnCalls[0]["sandboxPolicy"].(map[string]any)
	if sp1["type"] != "readOnly" || sp1["networkAccess"] != true {
		t.Fatalf("unexpected turn 1 sandboxPolicy: %#v", sp1)
	}

	// Verify Turn 2 leaves plan mode -> mode=default + readOnly (ask mode requires explicit user approval).
	cm2 := turnCalls[1]["collaborationMode"].(map[string]any)
	if cm2["mode"] != "default" {
		t.Fatalf("expected turn 2 collaborationMode=default, got %#v", cm2)
	}
	sp2 := turnCalls[1]["sandboxPolicy"].(map[string]any)
	if sp2["type"] != "readOnly" || sp2["networkAccess"] != true {
		t.Fatalf("unexpected turn 2 sandboxPolicy: %#v", sp2)
	}

	// Verify Turn 3 full_bypass omits collaborationMode and sets dangerFullAccess.
	if _, exists := turnCalls[2]["collaborationMode"]; exists {
		t.Fatalf("turn 3 should omit collaborationMode: %#v", turnCalls[2])
	}
	sp3 := turnCalls[2]["sandboxPolicy"].(map[string]any)
	if sp3["type"] != "dangerFullAccess" {
		t.Fatalf("unexpected turn 3 sandboxPolicy: %#v", sp3)
	}

	// Verify Turn 4 sandbox_auto omits collaborationMode and sets workspaceWrite.
	if _, exists := turnCalls[3]["collaborationMode"]; exists {
		t.Fatalf("turn 4 should omit collaborationMode: %#v", turnCalls[3])
	}
	sp4 := turnCalls[3]["sandboxPolicy"].(map[string]any)
	if sp4["type"] != "workspaceWrite" || sp4["networkAccess"] != true {
		t.Fatalf("unexpected turn 4 sandboxPolicy: %#v", sp4)
	}

	mu.Lock()
	defer mu.Unlock()
	sawRevertedNotice := false
	for _, ev := range events {
		if ev.Type == protocol.EventSystemNotice && ev.Payload["code"] == "thread_reverted" && ev.Payload["severity"] == "info" {
			sawRevertedNotice = true
		}
	}
	if !sawRevertedNotice {
		t.Fatalf("expected thread_reverted system notice, got %+v", events)
	}
}

func TestCodexCompactDoesNotFallbackOnNon32601Error(t *testing.T) {
	fakeBin := filepath.Join(t.TempDir(), "fake-codex-compact-err")
	script := `#!/usr/bin/env python3
import sys, json
for raw in sys.stdin:
    msg = json.loads(raw)
    m, rid = msg.get("method"), msg.get("id")
    if m == "initialize":
        print(json.dumps({"jsonrpc":"2.0","id":rid,"result":{}}), flush=True)
    elif m == "thread/start":
        print(json.dumps({"jsonrpc":"2.0","id":rid,"result":{"thread":{"id":"thr_c1"}}}), flush=True)
    elif m == "thread/compact/start":
        print(json.dumps({"jsonrpc":"2.0","id":rid,"error":{"code":-32000,"message":"busy"}}), flush=True)
    elif m == "thread/compact":
        print(json.dumps({"jsonrpc":"2.0","id":rid,"result":{"ok":True}}), flush=True)
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake codex: %v", err)
	}
	ad := &CodexAppServerAdapter{DefaultBinaryPath: fakeBin}
	w, err := ad.StartWorker(context.Background(), LaunchConfig{
		SessionID:        "ses_ce",
		WorkspacePath:    t.TempDir(),
		CodexHome:        t.TempDir(),
		ApprovalPolicy:   "ask",
		IdleSleepTimeout: 30 * time.Second,
	}, Callbacks{})
	if err != nil {
		t.Fatalf("StartWorker: %v", err)
	}
	defer w.Close()
	_, _ = w.StartThread(context.Background())
	if err := w.(CompactableWorker).CompactThread(context.Background()); err == nil || !strings.Contains(err.Error(), "-32000") {
		t.Fatalf("expected -32000 error without fallback, got %v", err)
	}
}

func TestCodexServerRequestsAndInteractiveResponses(t *testing.T) {
	outFile := filepath.Join(t.TempDir(), "responses.jsonl")
	fakeBin := filepath.Join(t.TempDir(), "fake-codex-sr")
	script := `#!/usr/bin/env python3
import sys, json
out_path = ` + `"` + outFile + `"` + `
for raw in sys.stdin:
    msg = json.loads(raw)
    if "method" not in msg and "id" in msg:
        with open(out_path, "a") as f:
            f.write(json.dumps(msg) + "\n")
        continue
    m, rid = msg.get("method"), msg.get("id")
    if m == "initialize":
        print(json.dumps({"jsonrpc":"2.0","id":rid,"result":{}}), flush=True)
    elif m == "thread/start":
        print(json.dumps({"jsonrpc":"2.0","id":rid,"result":{"thread":{"id":"thr_sr"}}}), flush=True)
        print(json.dumps({"jsonrpc":"2.0","id":"dyn1","method":"item/tool/call","params":{"tool":"foo"}}), flush=True)
        print(json.dumps({"jsonrpc":"2.0","id":"ui1","method":"item/tool/requestUserInput","params":{"turnId":"t1","questions":[{"id":"q1","header":"Env","question":"Which env?","options":[{"label":"staging"},{"label":"prod"}]}]}}), flush=True)
        print(json.dumps({"jsonrpc":"2.0","id":"perm1","method":"item/permissions/requestApproval","params":{"turnId":"t1","reason":"need net","cwd":"/repo","permissions":{"network":True}}}), flush=True)
        print(json.dumps({"jsonrpc":"2.0","id":"el1","method":"mcpServer/elicitation/request","params":{"turnId":"t1","serverName":"gh","message":"Enter token"}}), flush=True)
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake codex: %v", err)
	}

	var mu sync.Mutex
	approvals := make(map[string]ApprovalNotice)
	var events []Event
	ad := &CodexAppServerAdapter{DefaultBinaryPath: fakeBin}
	w, err := ad.StartWorker(context.Background(), LaunchConfig{
		SessionID:        "ses_sr",
		WorkspacePath:    t.TempDir(),
		CodexHome:        t.TempDir(),
		ApprovalPolicy:   "full_bypass", // user_input MUST still pause!
		IdleSleepTimeout: 30 * time.Second,
	}, Callbacks{
		OnApprovalRequest: func(req ApprovalNotice) {
			mu.Lock()
			approvals[req.Method] = req
			mu.Unlock()
		},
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
	_, _ = w.StartThread(context.Background())

	waitFor(t, 2*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		_, ok := approvals["item/tool/requestUserInput"]
		return ok
	}, "user_input approval")

	mu.Lock()
	uiReq := approvals["item/tool/requestUserInput"]
	mu.Unlock()
	if uiReq.Kind != "user_input" || len(uiReq.Questions) != 1 || !strings.Contains(uiReq.Title, "Which env?") {
		t.Fatalf("unexpected user_input ApprovalNotice: %+v", uiReq)
	}

	iw := w.(InteractiveApprovalWorker)
	if err := iw.ResolveApprovalWithAnswers(context.Background(), uiReq.ApprovalID, "allow_once", "", map[string][]string{
		"q1": {"staging"},
	}); err != nil {
		t.Fatalf("ResolveApprovalWithAnswers: %v", err)
	}

	waitFor(t, 2*time.Second, func() bool {
		raw, _ := os.ReadFile(outFile)
		return len(strings.Split(strings.TrimSpace(string(raw)), "\n")) >= 4
	}, "4 server request responses")

	raw, _ := os.ReadFile(outFile)
	resps := map[string]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var r map[string]any
		_ = json.Unmarshal([]byte(line), &r)
		id, _ := r["id"].(string)
		resps[id] = r["result"].(map[string]any)
	}
	if resps["dyn1"]["success"] != false || resps["dyn1"]["errorMessage"] != "client dynamic tools are not supported" {
		t.Fatalf("unexpected dyn1 response: %#v", resps["dyn1"])
	}
	wantUI := map[string]any{"answers": map[string]any{"q1": map[string]any{"answers": []any{"staging"}}}}
	if !reflect.DeepEqual(resps["ui1"], wantUI) {
		t.Fatalf("ui1 = %#v, want %#v", resps["ui1"], wantUI)
	}
	if resps["perm1"]["scope"] != "session" || resps["perm1"]["permissions"].(map[string]any)["network"] != true {
		t.Fatalf("unexpected perm1 auto-response: %#v", resps["perm1"])
	}
	if resps["el1"]["action"] != "accept" {
		t.Fatalf("unexpected el1 auto-response: %#v", resps["el1"])
	}

	// Unit-test remaining buildServerRequestResponse schemas.
	if got := buildServerRequestResponse("item/tool/requestUserInput", nil, "deny", map[string][]string{"q1": {"x"}}); len(got["answers"].(map[string]any)) != 0 {
		t.Fatalf("denied userInput must return empty answers map, got %#v", got)
	}
	if got := buildServerRequestResponse("item/permissions/requestApproval", map[string]any{"permissions": map[string]any{"fs": true}}, "allow_session", nil); got["scope"] != "session" {
		t.Fatalf("allow_session permissions scope = %#v", got)
	}
	if got := buildServerRequestResponse("item/permissions/requestApproval", map[string]any{"permissions": map[string]any{"fs": true}}, "deny", nil); len(got["permissions"].(map[string]any)) != 0 || got["scope"] != "turn" {
		t.Fatalf("deny permissions = %#v", got)
	}
	elAccept := buildServerRequestResponse("mcpServer/elicitation/request", nil, "allow_once", map[string][]string{"token": {"abc"}, "tags": {"a", "b"}})
	content := elAccept["content"].(map[string]any)
	if elAccept["action"] != "accept" || content["token"] != "abc" || !reflect.DeepEqual(content["tags"], []string{"a", "b"}) {
		t.Fatalf("elicitation accept = %#v", elAccept)
	}
	if got := buildServerRequestResponse("mcpServer/elicitation/request", nil, "cancel", nil); got["action"] != "cancel" || got["content"] != nil {
		t.Fatalf("elicitation cancel = %#v", got)
	}
	if mapDecisionToCodex("cancel") != "cancel" {
		t.Fatalf("mapDecisionToCodex(cancel) != cancel")
	}
}

func TestCodexNotificationsAndCollabExtensions(t *testing.T) {
	var events []Event
	w := &codexAppServerWorker{
		cfg:          LaunchConfig{SessionID: "ses_notif"},
		pendingTurns: make(map[string]*pendingTurnMeta),
		cb: Callbacks{
			OnEvent: func(ev Event) { events = append(events, ev) },
		},
	}

	w.handleNotification("item/commandExecution/outputDelta", []byte(`{"turnId":"t1","itemId":"c1","delta":"hi\n","stream":"stdout"}`))
	w.handleNotification("item/commandExecution/terminalInteraction", []byte(`{"turnId":"t1","itemId":"c1","stdin":"y\n"}`))
	w.handleNotification("item/fileChange/outputDelta", []byte(`{"turnId":"t1","itemId":"f1","delta":"patch"}`))
	w.handleNotification("item/mcpToolCall/progress", []byte(`{"turnId":"t1","itemId":"m1","message":"50%"}`))
	w.handleNotification("item/plan/delta", []byte(`{"turnId":"t1","itemId":"p1","delta":"- step"}`))
	w.handleNotification("thread/compacted", []byte(`{"turnId":"t1"}`))
	w.handleNotification("model/rerouted", []byte(`{"turnId":"t1","fromModel":"gpt-a","toModel":"gpt-b","reason":"quota"}`))
	w.handleNotification("warning", []byte(`{"message":"warn1"}`))
	w.handleNotification("configWarning", []byte(`{"summary":"cfgwarn"}`))
	w.handleNotification("deprecationNotice", []byte(`{"message":"dep"}`))
	w.handleNotification("item/started", []byte(`{"turnId":"t1","item":{"id":"iv1","type":"imageView","path":"/a.png"}}`))
	w.handleNotification("item/started", []byte(`{"turnId":"t1","item":{"id":"ig1","type":"imageGeneration"}}`))
	w.handleNotification("item/started", []byte(`{"turnId":"t1","item":{"id":"dt1","type":"dynamicToolCall","tool":"t"}}`))
	w.handleNotification("item/started", []byte(`{"turnId":"t1","item":{"id":"sl1","type":"sleep"}}`))
	w.handleNotification("item/started", []byte(`{"turnId":"t1","item":{"id":"sa1","type":"subAgentActivity","agentPath":"/root/worker","model":"gpt-5.3-codex","reasoningEffort":"high","receiverThreadIds":["t2"],"agentsStates":{"t2":"running"}}}`))
	w.handleNotification("item/completed", []byte(`{"turnId":"t1","item":{"id":"pl1","type":"plan","text":"1. First step\n- [x] Done step\n- Third step"}}`))
	w.handleNotification("item/completed", []byte(`{"turnId":"t1","item":{"id":"cc1","type":"contextCompaction"}}`))
	w.handleNotification("item/completed", []byte(`{"turnId":"t1","item":{"id":"er1","type":"enteredReviewMode","review":"PR #42"}}`))
	w.handleNotification("item/completed", []byte(`{"turnId":"t1","item":{"id":"xr1","type":"exitedReviewMode","review":"done"}}`))
	w.handleNotification("item/completed", []byte(`{"turnId":"t1","item":{"id":"fc1","type":"functionCallOutput"}}`))
	w.handleNotification("item/completed", []byte(`{"turnId":"t1","item":{"id":"hp1","type":"hookPrompt"}}`))

	if !IsCollabItemType("subAgentActivity") || !IsCollabItemType("sub_agent_activity") {
		t.Fatal("expected subAgentActivity to be recognized as collab item")
	}
	if mapCodexItemKind("imageView") != "image_view" || mapCodexItemKind("imageGeneration") != "image_gen" ||
		mapCodexItemKind("dynamicToolCall") != "dynamic_tool" || mapCodexItemKind("sleep") != "sleep" {
		t.Fatal("unexpected mapCodexItemKind mapping")
	}

	var countType = func(typ string) int {
		n := 0
		for _, ev := range events {
			if ev.Type == typ {
				n++
			}
		}
		return n
	}
	if countType(protocol.EventTerminalChunk) != 2 {
		t.Fatalf("expected 2 terminal.chunk events, got %d", countType(protocol.EventTerminalChunk))
	}
	if countType(protocol.EventToolOutputDelta) != 3 {
		t.Fatalf("expected 3 tool.output_delta events, got %d", countType(protocol.EventToolOutputDelta))
	}
	if countType(protocol.EventMessageDelta) != 1 || countType(protocol.EventMessageCompleted) != 1 {
		t.Fatalf("expected 1 message.delta and 1 message.completed, got %d/%d", countType(protocol.EventMessageDelta), countType(protocol.EventMessageCompleted))
	}
	if countType(protocol.EventSystemNotice) != 7 {
		t.Fatalf("expected 7 system.notice events (compacted+rerouted+2 warnings+contextCompaction+entered/exited review), got %d", countType(protocol.EventSystemNotice))
	}
	if countType(protocol.EventToolCompleted) != 0 {
		t.Fatalf("functionCallOutput and hookPrompt must be ignored, got %d tool.completed", countType(protocol.EventToolCompleted))
	}

	var sawPlanSteps, sawSubAgentMeta bool
	for _, ev := range events {
		if ev.Type == protocol.EventPlanUpdated && ev.ItemID == "pl1" {
			steps, _ := ev.Payload["steps"].([]map[string]any)
			if len(steps) == 3 && steps[0]["title"] == "First step" && steps[1]["status"] == "completed" && steps[2]["status"] == "pending" {
				sawPlanSteps = true
			}
		}
		if ev.Type == protocol.EventAgentSpawned && ev.ItemID == "sa1" {
			if ev.Payload["agent_path"] == "/root/worker" && ev.Payload["model"] == "gpt-5.3-codex" && ev.Payload["reasoning_effort"] == "high" && ev.Payload["receiver_thread_ids"] != nil && ev.Payload["agents_states"] != nil {
				sawSubAgentMeta = true
			}
		}
	}
	if !sawPlanSteps || !sawSubAgentMeta {
		t.Fatalf("missing parsed plan steps (%v) or subAgent metadata (%v)", sawPlanSteps, sawSubAgentMeta)
	}
}
