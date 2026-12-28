package main

import (
	"context"
	"testing"

	"github.com/mizaawa/mewhub/server/internal/config"
	"github.com/mizaawa/mewhub/server/internal/engine"
	"github.com/mizaawa/mewhub/server/internal/updater"
)

func TestMewhubdSelfTest(t *testing.T) {
	paths := config.ResolvePathsWithEnv(t.TempDir(), "linux", 1000)
	if err := runSelfTest(paths); err != nil {
		t.Fatalf("runSelfTest failed: %v", err)
	}
}

func TestResolveDaemonAgentKindAndRegistration(t *testing.T) {
	home := t.TempDir()
	paths := config.ResolvePathsWithEnv(home, "linux", 1000)

	// Default Codex instance registers Codex adapters and NOT claude-code.
	codexCfg := config.DefaultConfig()
	updCodex := updater.NewManager(home, "2.3.2", "0.180.0", "stable", "", nil, nil)
	regCodex, kindCodex, defCodex, _ := registerEnginesForAgent(context.Background(), paths, codexCfg, updCodex)
	if kindCodex != config.AgentKindCodex || defCodex != engine.EngineCodexAppServer {
		t.Fatalf("unexpected codex resolution: kind=%q def=%q", kindCodex, defCodex)
	}
	if _, ok := regCodex.Get(engine.EngineCodexAppServer); !ok {
		t.Fatalf("expected codex-appserver registered on codex instance")
	}
	if _, ok := regCodex.Get(engine.EngineCodexExec); !ok {
		t.Fatalf("expected codex-exec registered on codex instance")
	}
	if _, ok := regCodex.Get(engine.EngineClaudeCode); ok {
		t.Fatalf("did not expect claude-code registered on codex instance")
	}
	if st := updCodex.Status(); st.AgentKind != config.AgentKindCodex || st.AgentCLIVersion != codexVersion {
		t.Fatalf("unexpected codex updater status: %+v", st)
	}

	// Dedicated Claude instance registers ClaudeCodeAdapter and NOT codex-appserver/codex-exec.
	claudeCfg := config.DefaultConfig()
	claudeCfg.DefaultEngine = engine.EngineClaudeCode
	updClaude := updater.NewManager(home, "2.3.2", "0.180.0", "stable", "", nil, nil)
	regClaude, kindClaude, defClaude, _ := registerEnginesForAgent(context.Background(), paths, claudeCfg, updClaude)
	if kindClaude != config.AgentKindClaude || defClaude != engine.EngineClaudeCode {
		t.Fatalf("unexpected claude resolution: kind=%q def=%q", kindClaude, defClaude)
	}
	if _, ok := regClaude.Get(engine.EngineClaudeCode); !ok {
		t.Fatalf("expected claude-code registered on claude instance")
	}
	if _, ok := regClaude.Get(engine.EngineCodexAppServer); ok {
		t.Fatalf("did not expect codex-appserver registered on claude instance")
	}
	if _, ok := regClaude.Get(engine.EngineCodexExec); ok {
		t.Fatalf("did not expect codex-exec registered on claude instance")
	}
	if _, ok := regClaude.Get(engine.EngineShell); !ok {
		t.Fatalf("expected shell adapter registered on claude instance")
	}
	if _, ok := regClaude.Get(engine.EngineMock); !ok {
		t.Fatalf("expected mock adapter registered on claude instance")
	}
	if st := updClaude.Status(); st.AgentKind != config.AgentKindClaude {
		t.Fatalf("unexpected claude updater status: %+v", st)
	}
}
