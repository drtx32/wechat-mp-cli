package config

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The lock protocol is about PROCESSES: "a live holder keeps the lock", "a
// crashed holder does not wedge the CLI" and "competing writers serialize"
// cannot be proven with goroutines inside one process. The tests therefore
// re-execute this test binary as a helper that holds the lock, and observe
// what happens from the outside.
//
// The helper is marked with lockHelperEnv; the test binary's TestMain skips
// its own HOME override for a helper run, so the helper works on the same
// lock file as the test that started it.

const lockHelperEnv = "WECHAT_MP_CLI_TEST_LOCK_HELPER"

// TestLockHelperProcess is the helper the lock tests re-execute. It is not a
// test of its own: it skips unless the helper environment variable is set.
//
// The helper acquires the lock, announces that it holds it through a marker
// file, and then behaves as the caller asked: hold it for a while, wait for a
// signal, or die without releasing it.
func TestLockHelperProcess(t *testing.T) {
	if os.Getenv(lockHelperEnv) == "" {
		t.Skip("not a helper run")
	}
	name := os.Getenv("WECHAT_MP_CLI_TEST_LOCK_NAME")
	marker := os.Getenv("WECHAT_MP_CLI_TEST_MARKER")
	logPath := os.Getenv("WECHAT_MP_CLI_TEST_LOG")
	err := withFileLock(name, func() error {
		appendLogLine(logPath, "start")
		if marker != "" {
			if err := os.WriteFile(marker, []byte("held\n"), 0o600); err != nil {
				return err
			}
		}
		if os.Getenv("WECHAT_MP_CLI_TEST_CRASH") != "" {
			// Leave the lock behind the way a killed process does: no
			// deferred release runs.
			os.Exit(9)
		}
		if signal := os.Getenv("WECHAT_MP_CLI_TEST_SIGNAL"); signal != "" {
			if !waitForFileQuiet(signal, 30*time.Second) {
				return fmt.Errorf("the signal %s never appeared", signal)
			}
		}
		if raw := os.Getenv("WECHAT_MP_CLI_TEST_HOLD"); raw != "" {
			hold, err := time.ParseDuration(raw)
			if err != nil {
				return err
			}
			time.Sleep(hold)
		}
		appendLogLine(logPath, "end")
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "lock helper:", err)
		os.Exit(3)
	}
	os.Exit(0)
}

// lockHelper is a helper process that holds the lock.
type lockHelper struct {
	cmd *exec.Cmd
}

// startLockHelper re-executes the test binary as a lock helper.
func startLockHelper(t *testing.T, name string, env map[string]string) *lockHelper {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockHelperProcess$")
	cmd.Env = append(os.Environ(),
		lockHelperEnv+"=1",
		"WECHAT_MP_CLI_TEST_LOCK_NAME="+name,
	)
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting the lock helper: %v", err)
	}
	helper := &lockHelper{cmd: cmd}
	t.Cleanup(func() {
		if helper.cmd.Process != nil {
			_ = helper.cmd.Process.Kill()
		}
		_ = helper.cmd.Wait()
	})
	return helper
}

// wait waits for the helper to exit and returns its exit code.
func (h *lockHelper) wait(t *testing.T) int {
	t.Helper()
	_ = h.cmd.Wait()
	if h.cmd.ProcessState == nil {
		return -1
	}
	return h.cmd.ProcessState.ExitCode()
}

// appendLogLine appends one line to the shared log of the critical sections.
func appendLogLine(path, line string) {
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintln(f, line)
	_ = f.Close()
}

// waitForFile waits until a file exists.
func waitForFile(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	if !waitForFileQuiet(path, timeout) {
		t.Fatalf("the file %s did not appear within %s", path, timeout)
	}
}

// waitForFileQuiet waits until a file exists and reports whether it did. It
// is the variant the helper process uses: it cannot fail a test.
func waitForFileQuiet(path string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// readLogLines reads the recorded critical sections.
func readLogLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading the critical-section log: %v", err)
	}
	lines := []string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

// TestLockIsNotTakenFromALiveHolder is the regression for the P2 review
// finding: a holder whose critical section outlives the wait budget keeps
// the lock. Elapsed time alone does not make a lock stale — the owner
// heartbeats while it works.
func TestLockIsNotTakenFromALiveHolder(t *testing.T) {
	resetConfigDirForKeyringTest(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, "held")
	// The helper holds the lock for longer than a waiter's whole budget.
	helper := startLockHelper(t, configLockFile, map[string]string{
		"WECHAT_MP_CLI_TEST_MARKER": marker,
		"WECHAT_MP_CLI_TEST_HOLD":   "7s",
	})
	waitForFile(t, marker, 20*time.Second)

	// A second writer must wait and then give up — and must NOT take the
	// lock away from the holder.
	err := withFileLock(configLockFile, func() error { return nil })
	if err == nil {
		t.Fatal("the lock was taken from a live holder")
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("unexpected error: %v", err)
	}
	// The holder's lock is still in place.
	if _, statErr := os.Stat(lockPath(configLockFile)); statErr != nil {
		t.Fatalf("the holder's lock was broken: %v", statErr)
	}
	// The holder finishes normally and releases the lock.
	if code := helper.wait(t); code != 0 {
		t.Fatalf("the holder exited with %d", code)
	}
	if err := withFileLock(configLockFile, func() error { return nil }); err != nil {
		t.Fatalf("the lock was not released: %v", err)
	}
}

// TestLockIsRecoveredAfterACrashedHolder covers the other half of the
// protocol: an owner that dies without releasing must not wedge the CLI.
func TestLockIsRecoveredAfterACrashedHolder(t *testing.T) {
	resetConfigDirForKeyringTest(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, "held")
	helper := startLockHelper(t, configLockFile, map[string]string{
		"WECHAT_MP_CLI_TEST_MARKER": marker,
		"WECHAT_MP_CLI_TEST_CRASH":  "1",
	})
	waitForFile(t, marker, 20*time.Second)
	if code := helper.wait(t); code == 0 {
		t.Fatal("the crashing helper should not exit cleanly")
	}
	// The crashed process left the lock behind.
	if _, err := os.Stat(lockPath(configLockFile)); err != nil {
		t.Fatalf("the crashed holder should have left the lock behind: %v", err)
	}
	// A writer recovers it once the marker goes stale.
	deadline := time.Now().Add(30 * time.Second)
	for {
		err := withFileLock(configLockFile, func() error { return nil })
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the abandoned lock was never recovered: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// TestLockSerializesCompetingWriters asserts that competing processes never
// share the critical section.
func TestLockSerializesCompetingWriters(t *testing.T) {
	resetConfigDirForKeyringTest(t)
	dir := t.TempDir()
	logPath := filepath.Join(dir, "critical.log")
	const writers = 4
	helpers := make([]*lockHelper, 0, writers)
	for i := 0; i < writers; i++ {
		helpers = append(helpers, startLockHelper(t, configLockFile, map[string]string{
			"WECHAT_MP_CLI_TEST_LOG":  logPath,
			"WECHAT_MP_CLI_TEST_HOLD": "150ms",
		}))
	}
	for _, helper := range helpers {
		if code := helper.wait(t); code != 0 {
			t.Fatalf("a writer exited with %d", code)
		}
	}
	lines := readLogLines(t, logPath)
	if len(lines) != writers*2 {
		t.Fatalf("the critical sections logged %d line(s), want %d: %v", len(lines), writers*2, lines)
	}
	depth := 0
	for _, line := range lines {
		switch strings.Fields(line)[0] {
		case "start":
			depth++
		case "end":
			depth--
		default:
			t.Fatalf("unexpected log line %q", line)
		}
		if depth > 1 {
			t.Fatalf("two writers were in the critical section at once: %v", lines)
		}
		if depth < 0 {
			t.Fatalf("the critical sections are not balanced: %v", lines)
		}
	}
}

// TestReleaseDoesNotRemoveAnotherOwnersLock asserts that a holder which
// loses its lock to somebody else does not delete the new owner's lock when
// it exits.
func TestReleaseDoesNotRemoveAnotherOwnersLock(t *testing.T) {
	resetConfigDirForKeyringTest(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, "held")
	signal := filepath.Join(dir, "release")
	helper := startLockHelper(t, configLockFile, map[string]string{
		"WECHAT_MP_CLI_TEST_MARKER": marker,
		"WECHAT_MP_CLI_TEST_SIGNAL": signal,
	})
	waitForFile(t, marker, 20*time.Second)

	// Take the lock over the way a stale break would: the marker is
	// replaced by a new owner.
	path := lockPath(configLockFile)
	if err := os.Remove(path); err != nil {
		t.Fatalf("removing the marker: %v", err)
	}
	const otherToken = "other-owner-token"
	if err := os.WriteFile(path, []byte("424242 "+otherToken+"\n"), 0o600); err != nil {
		t.Fatalf("writing the new owner's marker: %v", err)
	}

	// Let the holder finish.
	if err := os.WriteFile(signal, []byte("go\n"), 0o600); err != nil {
		t.Fatalf("signalling the holder: %v", err)
	}
	if code := helper.wait(t); code != 0 {
		t.Fatalf("the holder exited with %d", code)
	}

	// The new owner's lock must still be there.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the other owner's lock was removed: %v", err)
	}
	if !strings.Contains(string(data), otherToken) {
		t.Fatalf("the other owner's lock was replaced: %q", data)
	}
}

// While a process owns the guard, an old marker is not evidence that the
// critical section is vacant. The marker may also be absent during a handoff.
func TestLockGuardSerializesStaleRecovery(t *testing.T) {
	resetConfigDirForKeyringTest(t)
	path := lockPath(configLockFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}

	guard, err := os.OpenFile(path+".guard", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = guard.Close() }()
	if locked, err := tryStateGuard(guard); err != nil || !locked {
		t.Fatalf("taking test guard: locked=%t, err=%v", locked, err)
	}

	if err := os.WriteFile(path, []byte("424242 abandoned\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stale := time.Now().Add(-2 * lockStaleAfter)
	if err := os.Chtimes(path, stale, stale); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "critical.log")
	waiter := startLockHelper(t, configLockFile, map[string]string{
		"WECHAT_MP_CLI_TEST_LOG": logPath,
	})
	if code := waiter.wait(t); code != 3 {
		t.Fatalf("waiter exit=%d; wanted timeout while guard is held", code)
	}
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Fatalf("waiter entered guarded section: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("waiter touched the stale marker before acquiring the guard: %v", err)
	}

	// A different state file has a different guard and remains usable.
	if err := withFileLock(tokenLockFile, func() error { return nil }); err != nil {
		t.Fatalf("unrelated lock blocked: %v", err)
	}
	unlockStateGuard(guard)
	const n = 5
	writers := make([]*lockHelper, 0, n)
	for i := 0; i < n; i++ {
		writers = append(writers, startLockHelper(t, configLockFile, map[string]string{
			"WECHAT_MP_CLI_TEST_LOG":  logPath,
			"WECHAT_MP_CLI_TEST_HOLD": "100ms",
		}))
	}
	for _, writer := range writers {
		if code := writer.wait(t); code != 0 {
			t.Fatalf("writer exit=%d after abandoned marker recovery", code)
		}
	}
	if got := strings.Join(readLogLines(t, logPath), " "); got != strings.TrimSpace(strings.Repeat("start end ", n)) {
		t.Fatalf("callbacks overlapped or did not all finish: %s", got)
	}
}
