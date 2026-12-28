package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mizaawa/mewhub/server/internal/config"
)

func TestQRCodeEncodingAndTerminalRender(t *testing.T) {
	payload := "mewhub://pair/v1?d=eyJ2IjoxLCJub2RlX2lkIjoiZWQyNTUxOTphYmMiLCJhZGRyZXNzIjoiMjAzLjAuMTEzLjEwIiwicG9ydCI6ODQ0MywidXNlX3RscyI6dHJ1ZX0"
	mat, err := EncodeQRMatrix([]byte(payload))
	if err != nil {
		t.Fatalf("EncodeQRMatrix: %v", err)
	}
	n := len(mat)
	if n < 21 || (n-17)%4 != 0 {
		t.Fatalf("invalid QR matrix dimension: %d", n)
	}
	// Verify top-left finder pattern outer dark ring (0,0)..(0,6).
	for i := 0; i < 7; i++ {
		if !mat[0][i] || !mat[6][i] || !mat[i][0] || !mat[i][6] {
			t.Fatalf("finder pattern border corrupted at %d", i)
		}
	}

	rendered, err := RenderTerminalQR(payload)
	if err != nil {
		t.Fatalf("RenderTerminalQR: %v", err)
	}
	if !strings.ContainsRune(rendered, '█') || !strings.ContainsRune(rendered, '▀') {
		t.Fatalf("expected UTF-8 half-block characters in rendered QR")
	}
}

func TestInstallApplyAndKeyRotateAndDoctor(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	home := t.TempDir()
	ws := filepath.Join(home, "myrepo")
	_ = os.MkdirAll(ws, 0o755)

	if err := cmdInstall([]string{"--apply", "--home", home, "--port", "9443", "--workspace", ws, "--with-docker"}); err != nil {
		t.Fatalf("cmdInstall: %v", err)
	}
	paths := config.ResolvePathsWithEnv(home, "linux", 1000)
	cfg, err := config.Load(paths.ConfigFile)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if cfg.ListenPort != 9443 || !strings.HasPrefix(cfg.AccessSecretHash, "$argon2id$") {
		t.Fatalf("unexpected installed config: port=%d hash=%s", cfg.ListenPort, cfg.AccessSecretHash)
	}
	if _, err := os.Stat(filepath.Join(home, "docker-compose.work.yml")); err != nil {
		t.Fatalf("expected docker-compose.work.yml rendered: %v", err)
	}

	oldHash := cfg.AccessSecretHash
	if err := cmdKey([]string{"rotate", "--home", home}); err != nil {
		t.Fatalf("cmdKey rotate: %v", err)
	}
	cfg2, _ := config.Load(paths.ConfigFile)
	if cfg2.AccessSecretHash == oldHash {
		t.Fatalf("expected Argon2id hash to change after key rotate")
	}

	if err := cmdDoctor([]string{"--home", home}); err != nil {
		t.Fatalf("cmdDoctor: %v", err)
	}
}

func TestRenderSystemdUnitRootVsUser(t *testing.T) {
	home := t.TempDir()
	paths := config.ResolvePathsWithEnv(home, "linux", 1000)
	data := map[string]any{
		"HomeDir":     paths.HomeDir,
		"ServiceUser": "alice",
	}

	// Non-root user unit MUST omit User= and negative OOMScoreAdjust=, and target default.target.
	userUnit, err := renderSystemdUnit(paths, data, false)
	if err != nil {
		t.Fatalf("renderSystemdUnit(user): %v", err)
	}
	if strings.Contains(userUnit, "User=") {
		t.Fatalf("non-root systemd user unit must not contain User=:\n%s", userUnit)
	}
	if strings.Contains(userUnit, "OOMScoreAdjust=-") {
		t.Fatalf("non-root systemd user unit must not contain negative OOMScoreAdjust=:\n%s", userUnit)
	}
	if !strings.Contains(userUnit, "WantedBy=default.target") {
		t.Fatalf("non-root systemd user unit must use WantedBy=default.target:\n%s", userUnit)
	}
	if !strings.Contains(userUnit, "%h/.local/opt/go/bin") || !strings.Contains(userUnit, "%h/.local/opt/node/bin") {
		t.Fatalf("non-root systemd user unit missing Go/Node PATH entries:\n%s", userUnit)
	}

	// Root system unit includes User= and WantedBy=multi-user.target.
	rootUnit, err := renderSystemdUnit(paths, data, true)
	if err != nil {
		t.Fatalf("renderSystemdUnit(root): %v", err)
	}
	if !strings.Contains(rootUnit, "User=alice") || !strings.Contains(rootUnit, "WantedBy=multi-user.target") {
		t.Fatalf("root systemd unit missing User= or WantedBy=multi-user.target:\n%s", rootUnit)
	}
	if !strings.Contains(rootUnit, "/usr/local/go/bin") || !strings.Contains(rootUnit, "/usr/local/node/bin") {
		t.Fatalf("root systemd unit missing Go/Node PATH entries:\n%s", rootUnit)
	}
}

