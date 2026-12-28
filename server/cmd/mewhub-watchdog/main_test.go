package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWatchdogTentativeTwoCrashAutoRollbackAndBlacklist(t *testing.T) {
	home := t.TempDir()
	relV1 := filepath.Join(home, "releases", "2.0.0")
	relV2 := filepath.Join(home, "releases", "2.0.1")
	_ = os.MkdirAll(filepath.Join(relV1, "bin"), 0o755)
	_ = os.MkdirAll(filepath.Join(relV2, "bin"), 0o755)
	_ = os.MkdirAll(filepath.Join(home, "state"), 0o700)

	readySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer readySrv.Close()

	v1Script := "#!/bin/sh\nexec sleep 30\n"
	v2Script := "#!/bin/sh\nexit 1\n"
	_ = os.WriteFile(filepath.Join(relV1, "bin", "mewhubd"), []byte(v1Script), 0o755)
	_ = os.WriteFile(filepath.Join(relV2, "bin", "mewhubd"), []byte(v2Script), 0o755)

	_ = os.Symlink(relV1, filepath.Join(home, "previous"))
	_ = os.Symlink(relV2, filepath.Join(home, "current"))

	sup := newSupervisor(home, readySrv.URL+"/readyz", 2*time.Second, 150*time.Millisecond)
	sup.restartDelay = 50 * time.Millisecond

	if err := sup.saveUpdaterState(updaterState{
		CurrentVersion:  "2.0.1",
		PreviousVersion: "2.0.0",
		State:           "tentative",
		Tentative:       true,
	}); err != nil {
		t.Fatalf("saveUpdaterState: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		sup.run(ctx)
		close(done)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := sup.statusSnapshot()
		if st.Ready && st.UpdaterState.CurrentVersion == "2.0.0" && st.UpdaterState.State == "rolled_back" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	st := sup.statusSnapshot()
	if !st.Ready || st.UpdaterState.CurrentVersion != "2.0.0" {
		cancel()
		<-done
		t.Fatalf("expected auto-rollback to 2.0.0 and ready=true, got %+v", st)
	}

	curTarget, err := os.Readlink(filepath.Join(home, "current"))
	if err != nil || filepath.Base(curTarget) != "2.0.0" {
		cancel()
		<-done
		t.Fatalf("expected current symlink -> 2.0.0, got %q err=%v", curTarget, err)
	}

	rawBad, err := os.ReadFile(filepath.Join(home, "state", badVersionsFileName))
	if err != nil {
		cancel()
		<-done
		t.Fatalf("read bad-versions.json: %v", err)
	}
	var bad []badVersionEntry
	if err := json.Unmarshal(rawBad, &bad); err != nil || len(bad) != 1 || bad[0].Version != "2.0.1" {
		cancel()
		<-done
		t.Fatalf("expected 2.0.1 in bad-versions.json, got %s", string(rawBad))
	}

	// Verify minimal safe-mode status socket serves /status cleanly.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go sup.serveSafeMode(ctx, ln)
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial safe mode: %v", err)
	}
	_, _ = conn.Write([]byte("GET /status HTTP/1.1\r\nHost: localhost\r\n\r\n"))
	line, _ := bufio.NewReader(conn).ReadString('\n')
	_ = conn.Close()
	if !strings.Contains(line, "200 OK") {
		t.Fatalf("expected 200 OK from safe-mode /status, got %q", line)
	}

	cancel()
	<-done
}

func TestWatchdogSymlinkSwitchRestartsWithoutCrashPenaltyOrRollback(t *testing.T) {
	home := t.TempDir()
	relPrev := filepath.Join(home, "releases", "2.0.0")
	relV1 := filepath.Join(home, "releases", "2.0.1")
	relV2 := filepath.Join(home, "releases", "2.2.1")
	for _, dir := range []string{relPrev, relV1, relV2} {
		_ = os.MkdirAll(filepath.Join(dir, "bin"), 0o755)
	}
	_ = os.MkdirAll(filepath.Join(home, "state"), 0o700)
	marker := filepath.Join(home, "started.log")

	readySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer readySrv.Close()

	makeScript := func(ver string) []byte {
		return []byte("#!/bin/sh\necho " + ver + " >> \"" + marker + "\"\nexec sleep 30\n")
	}
	_ = os.WriteFile(filepath.Join(relPrev, "bin", "mewhubd"), makeScript("2.0.0"), 0o755)
	_ = os.WriteFile(filepath.Join(relV1, "bin", "mewhubd"), makeScript("2.0.1"), 0o755)
	_ = os.WriteFile(filepath.Join(relV2, "bin", "mewhubd"), makeScript("2.2.1"), 0o755)

	_ = os.Symlink(relPrev, filepath.Join(home, "previous"))
	_ = os.Symlink(relV1, filepath.Join(home, "current"))

	sup := newSupervisor(home, readySrv.URL+"/readyz", 2*time.Second, 5*time.Second)
	sup.symlinkPollInterval = 40 * time.Millisecond
	sup.fastRestartDelay = 40 * time.Millisecond
	sup.restartDelay = 2 * time.Second

	if err := sup.saveUpdaterState(updaterState{
		CurrentVersion:  "2.0.1",
		PreviousVersion: "2.0.0",
		State:           "tentative",
		Tentative:       true,
	}); err != nil {
		t.Fatalf("saveUpdaterState: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		sup.run(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()

	// Wait until 2.0.1 starts and is ready (still unconfirmed because confirmHold is 5s).
	waitUntil := time.Now().Add(3 * time.Second)
	for time.Now().Before(waitUntil) {
		raw, _ := os.ReadFile(marker)
		if sup.statusSnapshot().Ready && strings.Contains(string(raw), "2.0.1") {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !sup.statusSnapshot().Ready {
		t.Fatalf("timed out waiting for initial 2.0.1 ready state: %+v", sup.statusSnapshot())
	}

	// Atomically flip current -> 2.2.1 while 2.0.1 is running and unconfirmed.
	tmpLink := filepath.Join(home, "current.tmp")
	_ = os.Remove(tmpLink)
	if err := os.Symlink(relV2, tmpLink); err != nil {
		t.Fatalf("symlink tmp: %v", err)
	}
	if err := os.Rename(tmpLink, filepath.Join(home, "current")); err != nil {
		t.Fatalf("rename current: %v", err)
	}

	// Expect automatic relaunch into 2.2.1 after the graceful symlink-switch window.
	switchDeadline := time.Now().Add(3 * time.Second)
	var switchedReady bool
	for time.Now().Before(switchDeadline) {
		raw, _ := os.ReadFile(marker)
		st := sup.statusSnapshot()
		if st.Ready && strings.Contains(string(raw), "2.2.1") {
			switchedReady = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !switchedReady {
		raw, _ := os.ReadFile(marker)
		t.Fatalf("expected fast relaunch into 2.2.1, marker=%q status=%+v", string(raw), sup.statusSnapshot())
	}

	st := sup.statusSnapshot()
	if st.ConsecutiveCrash != 0 || st.UpdaterState.TentativeCrashes != 0 || st.UpdaterState.State == "rolled_back" {
		t.Fatalf("expected 0 crash penalty and no rollback on symlink switch, got %+v", st)
	}
	curTarget, err := os.Readlink(filepath.Join(home, "current"))
	if err != nil || curTarget != relV2 {
		t.Fatalf("expected current symlink to stay on %s, got %q err=%v", relV2, curTarget, err)
	}
	if _, err := os.Stat(filepath.Join(home, "state", badVersionsFileName)); err == nil {
		t.Fatal("expected no bad-versions.json on symlink switch")
	}
}

func TestWatchdogSafeModeRestartEndpointWithoutCrashPenalty(t *testing.T) {
	home := t.TempDir()
	relPrev := filepath.Join(home, "releases", "2.0.0")
	relV1 := filepath.Join(home, "releases", "2.0.1")
	_ = os.MkdirAll(filepath.Join(relPrev, "bin"), 0o755)
	_ = os.MkdirAll(filepath.Join(relV1, "bin"), 0o755)
	_ = os.MkdirAll(filepath.Join(home, "state"), 0o700)

	readySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer readySrv.Close()

	script := "#!/bin/sh\nexec sleep 30\n"
	_ = os.WriteFile(filepath.Join(relPrev, "bin", "mewhubd"), []byte(script), 0o755)
	_ = os.WriteFile(filepath.Join(relV1, "bin", "mewhubd"), []byte(script), 0o755)
	_ = os.Symlink(relPrev, filepath.Join(home, "previous"))
	_ = os.Symlink(relV1, filepath.Join(home, "current"))

	sup := newSupervisor(home, readySrv.URL+"/readyz", 2*time.Second, 5*time.Second)
	sup.symlinkPollInterval = 500 * time.Millisecond
	sup.fastRestartDelay = 40 * time.Millisecond
	sup.restartDelay = 2 * time.Second

	if err := sup.saveUpdaterState(updaterState{
		CurrentVersion:  "2.0.1",
		PreviousVersion: "2.0.0",
		State:           "tentative",
		Tentative:       true,
	}); err != nil {
		t.Fatalf("saveUpdaterState: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		sup.run(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go sup.serveSafeMode(ctx, ln)

	// Wait until initial child is ready (still tentative & unconfirmed).
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if sup.statusSnapshot().Ready {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	firstPID := sup.statusSnapshot().ChildPID
	if firstPID == 0 {
		t.Fatalf("expected running child PID, got %+v", sup.statusSnapshot())
	}

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial safe mode: %v", err)
	}
	_, _ = conn.Write([]byte("POST /restart HTTP/1.1\r\nHost: localhost\r\nContent-Length: 0\r\n\r\n"))
	br := bufio.NewReader(conn)
	statusLine, _ := br.ReadString('\n')
	var bodyBuf strings.Builder
	for {
		line, rerr := br.ReadString('\n')
		if rerr != nil {
			bodyBuf.WriteString(line)
			break
		}
		bodyBuf.WriteString(line)
	}
	_ = conn.Close()
	if !strings.Contains(statusLine, "200 OK") || !strings.Contains(bodyBuf.String(), `"restarting":true`) {
		t.Fatalf("unexpected POST /restart response: status=%q body=%q", statusLine, bodyBuf.String())
	}

	restartDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(restartDeadline) {
		st := sup.statusSnapshot()
		if st.Ready && st.TotalRestarts >= 2 && st.ChildPID != 0 && st.ChildPID != firstPID {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	st := sup.statusSnapshot()
	if !st.Ready || st.TotalRestarts < 2 || st.ChildPID == firstPID {
		t.Fatalf("expected restarted child after POST /restart, firstPID=%d got %+v", firstPID, st)
	}
	if st.ConsecutiveCrash != 0 || st.UpdaterState.TentativeCrashes != 0 || st.UpdaterState.State == "rolled_back" {
		t.Fatalf("expected 0 crash penalty and no rollback on POST /restart, got %+v", st)
	}
	if _, err := os.Stat(filepath.Join(home, "state", badVersionsFileName)); err == nil {
		t.Fatal("expected no bad-versions.json on POST /restart")
	}
}

func TestWatchdogSymlinkSwitchWaitsForGracefulExit(t *testing.T) {
	home := t.TempDir()
	relV1 := filepath.Join(home, "releases", "2.3.1")
	relV2 := filepath.Join(home, "releases", "2.3.2")
	for _, dir := range []string{relV1, relV2} {
		_ = os.MkdirAll(filepath.Join(dir, "bin"), 0o755)
	}
	_ = os.MkdirAll(filepath.Join(home, "state"), 0o700)
	termLog := filepath.Join(home, "sigterm.log")
	startedLog := filepath.Join(home, "started.log")
	switchFile := filepath.Join(home, "do-exit")

	readySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer readySrv.Close()

	// v1 traps SIGTERM and records it; exits cleanly on its own 150ms after switchFile appears.
	v1Script := "#!/bin/sh\n" +
		"trap 'echo sigterm >> \"" + termLog + "\"; exit 143' TERM\n" +
		"echo 2.3.1 >> \"" + startedLog + "\"\n" +
		"while [ ! -f \"" + switchFile + "\" ]; do sleep 0.02; done\n" +
		"sleep 0.15\n" +
		"exit 0\n"
	v2Script := "#!/bin/sh\necho 2.3.2 >> \"" + startedLog + "\"\nexec sleep 30\n"
	_ = os.WriteFile(filepath.Join(relV1, "bin", "mewhubd"), []byte(v1Script), 0o755)
	_ = os.WriteFile(filepath.Join(relV2, "bin", "mewhubd"), []byte(v2Script), 0o755)
	_ = os.Symlink(relV1, filepath.Join(home, "current"))

	sup := newSupervisor(home, readySrv.URL+"/readyz", 2*time.Second, 5*time.Second)
	sup.symlinkPollInterval = 40 * time.Millisecond
	sup.fastRestartDelay = 40 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		sup.run(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()

	waitReady := time.Now().Add(3 * time.Second)
	for time.Now().Before(waitReady) {
		if sup.statusSnapshot().Ready {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !sup.statusSnapshot().Ready {
		t.Fatalf("timed out waiting for v1 ready")
	}

	tmpLink := filepath.Join(home, "current.tmp")
	_ = os.Remove(tmpLink)
	if err := os.Symlink(relV2, tmpLink); err != nil {
		t.Fatalf("symlink tmp: %v", err)
	}
	if err := os.Rename(tmpLink, filepath.Join(home, "current")); err != nil {
		t.Fatalf("rename current: %v", err)
	}
	_ = os.WriteFile(switchFile, []byte("1"), 0o644)

	deadline := time.Now().Add(2 * time.Second)
	var sawV2 bool
	for time.Now().Before(deadline) {
		raw, _ := os.ReadFile(startedLog)
		if sup.statusSnapshot().Ready && strings.Contains(string(raw), "2.3.2") {
			sawV2 = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !sawV2 {
		raw, _ := os.ReadFile(startedLog)
		t.Fatalf("expected relaunch into 2.3.2, startedLog=%q status=%+v", string(raw), sup.statusSnapshot())
	}
	if rawTerm, err := os.ReadFile(termLog); err == nil && strings.TrimSpace(string(rawTerm)) != "" {
		t.Fatalf("expected v1 to exit gracefully without SIGTERM during grace window, got %q", string(rawTerm))
	}
}

