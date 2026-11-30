package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const fakeXRayScript = `#!/bin/sh
dir=$(dirname "$0")
if [ "$1" = "api" ]; then
  printf '%s' '{"stat":[]}'
  exit 0
fi
if [ "$1" = "run" ] && [ "$2" = "-test" ]; then
  printf 'test\n' >> "$dir/tests"
  if [ -f "$dir/fail-test" ]; then
    printf 'candidate contained a private value\n' >&2
    exit 1
  fi
  exit 0
fi
if [ "$1" = "run" ]; then
  if [ -f "$dir/fail-start" ]; then
    rm -f "$dir/fail-start"
    exit 1
  fi
  if [ "$3" != "$dir/config.json" ]; then
    cp "$dir/config.json" "$dir/active-during-candidate"
  fi
  printf '%s\n' "$3" >> "$dir/start-configs"
  printf '%s\n' "$$" >> "$dir/starts"
  trap 'printf "%s\n" "$$" >> "$dir/stops"; exit 0' TERM INT
  while true; do sleep 1; done
fi
exit 2
`

func newFakeSupervisor(t *testing.T, initialConfig map[string]any, manageProcess bool) *Supervisor {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("test helper is a POSIX shell script")
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "xray")
	if err := os.WriteFile(binary, []byte(fakeXRayScript), 0700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, "config.json")
	if initialConfig != nil {
		canonical, _ := canonicalForTest(t, initialConfig)
		if err := os.WriteFile(configPath, canonical, 0600); err != nil {
			t.Fatal(err)
		}
	}
	supervisor := NewSupervisor(SupervisorConfig{
		Binary:             binary,
		ConfigPath:         configPath,
		ManageProcess:      manageProcess,
		RestartDelay:       20 * time.Millisecond,
		StartupGracePeriod: 50 * time.Millisecond,
		ShutdownTimeout:    3 * time.Second,
	})
	if err := supervisor.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(supervisor.Shutdown)
	if initialConfig != nil && manageProcess {
		waitForCondition(t, func() bool { return lineCount(filepath.Join(dir, "starts")) == 1 }, "initial XRay start")
	}
	return supervisor
}

func TestSupervisorApplyRollbackRestartAndIdempotency(t *testing.T) {
	oldConfig := map[string]any{"marker": "old", "log": map[string]any{"loglevel": "warning"}}
	supervisor := newFakeSupervisor(t, oldConfig, true)
	dir := filepath.Dir(supervisor.configPath)
	oldCanonical, _ := canonicalForTest(t, oldConfig)

	newConfig := map[string]any{"marker": "new", "private_key": "do-not-log-this"}
	newPayload := payloadForTest(t, json.Number("2"), newConfig)
	parsed, err := ParseConfigPayload(newPayload)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, "fail-test"), []byte("1"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := supervisor.Apply(context.Background(), parsed); err == nil {
		t.Fatal("expected candidate validation to fail")
	} else if strings.Contains(err.Error(), "do-not-log-this") || strings.Contains(err.Error(), "private value") {
		t.Fatalf("validation error leaked sensitive output: %v", err)
	}
	if got := readTestFile(t, supervisor.configPath); string(got) != string(oldCanonical) {
		t.Fatalf("active config changed after invalid candidate: %s", got)
	}
	if got := lineCount(filepath.Join(dir, "starts")); got != 1 {
		t.Fatalf("XRay starts after invalid candidate = %d, want 1", got)
	}
	if err := os.Remove(filepath.Join(dir, "fail-test")); err != nil {
		t.Fatal(err)
	}

	parsed.Hash = strings.Repeat("0", 64)
	if _, err := supervisor.Apply(context.Background(), parsed); err == nil {
		t.Fatal("expected hash mismatch")
	}
	if got := readTestFile(t, supervisor.configPath); string(got) != string(oldCanonical) {
		t.Fatal("active config changed after hash mismatch")
	}
	parsed, err = ParseConfigPayload(newPayload)
	if err != nil {
		t.Fatal(err)
	}
	result, err := supervisor.Apply(context.Background(), parsed)
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if !result.Restarted {
		t.Fatal("valid config did not restart XRay")
	}
	newCanonical, _ := canonicalForTest(t, newConfig)
	if got := readTestFile(t, supervisor.configPath); string(got) != string(newCanonical) {
		t.Fatalf("active config = %s, want %s", got, newCanonical)
	}
	waitForCondition(t, func() bool { return lineCount(filepath.Join(dir, "starts")) == 2 }, "XRay restart after valid config")
	if got := readTestFile(t, filepath.Join(dir, "active-during-candidate")); string(got) != string(oldCanonical) {
		t.Fatalf("active config changed before candidate startup: %s", got)
	}
	assertAppliedState(t, supervisor.statePath, 2, parsed.Hash)

	result, err = supervisor.Apply(context.Background(), parsed)
	if err != nil {
		t.Fatal(err)
	}
	if result.Restarted || lineCount(filepath.Join(dir, "starts")) != 2 {
		t.Fatal("identical revision/hash caused an extra restart")
	}

	parsed.Revision = 3
	result, err = supervisor.Apply(context.Background(), parsed)
	if err != nil {
		t.Fatal(err)
	}
	if result.Restarted || lineCount(filepath.Join(dir, "starts")) != 2 {
		t.Fatal("unchanged canonical config caused an extra restart")
	}
	assertAppliedState(t, supervisor.statePath, 3, parsed.Hash)

	supervisor.mu.Lock()
	child := supervisor.child
	supervisor.mu.Unlock()
	if child == nil {
		t.Fatal("XRay child is not running")
	}
	if err := child.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, func() bool { return lineCount(filepath.Join(dir, "starts")) == 3 }, "automatic XRay restart")

	supervisor.Shutdown()
	waitForCondition(t, func() bool { return lineCount(filepath.Join(dir, "stops")) >= 2 }, "graceful XRay shutdown")
}

func TestSupervisorRejectsStaleAndConflictingPersistedRevisions(t *testing.T) {
	activeConfig := map[string]any{"marker": "persisted"}
	supervisor := newFakeSupervisor(t, activeConfig, true)
	dir := filepath.Dir(supervisor.configPath)
	_, activeHash := canonicalForTest(t, activeConfig)
	if err := writeFileAtomic(supervisor.statePath, mustMarshalState(ConfigPayload{Revision: 10, Hash: activeHash})); err != nil {
		t.Fatal(err)
	}

	// Restart to prove that the guard uses persisted state, not only memory.
	supervisor.Shutdown()
	if err := supervisor.Start(); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, func() bool { return lineCount(filepath.Join(dir, "starts")) == 2 }, "XRay restart with persisted state")

	activeBefore := string(readTestFile(t, supervisor.configPath))
	stateBefore := string(readTestFile(t, supervisor.statePath))
	startsBefore := lineCount(filepath.Join(dir, "starts"))
	testsBefore := lineCount(filepath.Join(dir, "tests"))
	tests := []struct {
		name     string
		revision json.Number
		config   map[string]any
		wantErr  string
	}{
		{name: "older revision", revision: json.Number("9"), config: map[string]any{"marker": "older"}, wantErr: "stale config revision"},
		{name: "same revision different hash", revision: json.Number("10"), config: map[string]any{"marker": "conflict"}, wantErr: "conflicting config hash"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			candidate, err := ParseConfigPayload(payloadForTest(t, tt.revision, tt.config))
			if err != nil {
				t.Fatal(err)
			}
			// A read-only directory turns any attempted candidate write into an
			// error, so the expected revision error proves the guard runs first.
			if err := os.Chmod(dir, 0500); err != nil {
				t.Fatal(err)
			}
			_, applyErr := supervisor.Apply(context.Background(), candidate)
			if err := os.Chmod(dir, 0750); err != nil {
				t.Fatal(err)
			}
			if applyErr == nil || !strings.Contains(applyErr.Error(), tt.wantErr) {
				t.Fatalf("Apply() error = %v, want substring %q", applyErr, tt.wantErr)
			}
			if got := string(readTestFile(t, supervisor.configPath)); got != activeBefore {
				t.Fatalf("active config changed: got %s, want %s", got, activeBefore)
			}
			if got := string(readTestFile(t, supervisor.statePath)); got != stateBefore {
				t.Fatalf("applied state changed: got %s, want %s", got, stateBefore)
			}
			if got := lineCount(filepath.Join(dir, "starts")); got != startsBefore {
				t.Fatalf("XRay starts = %d, want %d", got, startsBefore)
			}
			if got := lineCount(filepath.Join(dir, "tests")); got != testsBefore {
				t.Fatalf("candidate reached xray run -test: tests = %d, want %d", got, testsBefore)
			}
			temporary, err := filepath.Glob(filepath.Join(dir, ".xray-config-*"))
			if err != nil {
				t.Fatal(err)
			}
			if len(temporary) != 0 {
				t.Fatalf("candidate files left behind: %v", temporary)
			}
		})
	}

	newerSameConfig, err := ParseConfigPayload(payloadForTest(t, json.Number("11"), activeConfig))
	if err != nil {
		t.Fatal(err)
	}
	result, err := supervisor.Apply(context.Background(), newerSameConfig)
	if err != nil {
		t.Fatal(err)
	}
	if result.Restarted || lineCount(filepath.Join(dir, "starts")) != startsBefore {
		t.Fatal("newer revision with unchanged canonical config restarted XRay")
	}
	if got := lineCount(filepath.Join(dir, "tests")); got != testsBefore {
		t.Fatal("unchanged canonical config unexpectedly created and tested a candidate")
	}
	assertAppliedState(t, supervisor.statePath, 11, activeHash)
}

func TestSupervisorWaitsForInitialConfig(t *testing.T) {
	supervisor := newFakeSupervisor(t, nil, true)
	dir := filepath.Dir(supervisor.configPath)
	if got := lineCount(filepath.Join(dir, "starts")); got != 0 {
		t.Fatalf("XRay starts without config = %d", got)
	}

	config := map[string]any{"inbounds": []any{}}
	payload := payloadForTest(t, json.Number("1"), config)
	parsed, err := ParseConfigPayload(payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := supervisor.Apply(context.Background(), parsed); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, func() bool { return lineCount(filepath.Join(dir, "starts")) == 1 }, "first XRay start")
	if _, err := os.Stat(supervisor.configPath); err != nil {
		t.Fatalf("last-known-good config was not saved: %v", err)
	}
}

func TestSupervisorCandidateHasJSONSuffix(t *testing.T) {
	supervisor := newFakeSupervisor(t, nil, false)
	parsed, err := ParseConfigPayload(payloadForTest(t, json.Number("1"), map[string]any{"marker": "json"}))
	if err != nil {
		t.Fatal(err)
	}

	validatorCalled := false
	supervisor.validateConfig = func(_ context.Context, _ string, candidatePath string) error {
		validatorCalled = true
		if filepath.Ext(candidatePath) != ".json" {
			t.Fatalf("candidate extension = %q, want .json", filepath.Ext(candidatePath))
		}
		if filepath.Dir(candidatePath) != filepath.Dir(supervisor.configPath) {
			t.Fatalf("candidate directory = %q, want %q", filepath.Dir(candidatePath), filepath.Dir(supervisor.configPath))
		}
		return nil
	}
	if _, err := supervisor.Apply(context.Background(), parsed); err != nil {
		t.Fatal(err)
	}
	if !validatorCalled {
		t.Fatal("candidate validator was not called")
	}
}

func TestSupervisorRestoresLastKnownGoodWhenRestartFails(t *testing.T) {
	oldConfig := map[string]any{"marker": "stable"}
	supervisor := newFakeSupervisor(t, oldConfig, true)
	dir := filepath.Dir(supervisor.configPath)
	oldCanonical, _ := canonicalForTest(t, oldConfig)
	stable, err := ParseConfigPayload(payloadForTest(t, json.Number("1"), oldConfig))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := supervisor.Apply(context.Background(), stable); err != nil {
		t.Fatal(err)
	}
	oldState := string(readTestFile(t, supervisor.statePath))

	parsed, err := ParseConfigPayload(payloadForTest(t, json.Number("2"), map[string]any{"marker": "new"}))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fail-start"), []byte("1"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := supervisor.Apply(context.Background(), parsed); err == nil {
		t.Fatal("expected XRay start failure")
	}
	if got := readTestFile(t, supervisor.configPath); string(got) != string(oldCanonical) {
		t.Fatalf("active last-known-good config changed on failed start: %s", got)
	}
	if got := string(readTestFile(t, supervisor.statePath)); got != oldState {
		t.Fatalf("applied state changed on failed start: %s", got)
	}
	waitForCondition(t, func() bool { return lineCount(filepath.Join(dir, "starts")) == 2 }, "previous XRay restart")
}

func TestSupervisorRestoresPreviousXRayWhenStateActivationFails(t *testing.T) {
	oldConfig := map[string]any{"marker": "stable"}
	supervisor := newFakeSupervisor(t, oldConfig, true)
	dir := filepath.Dir(supervisor.configPath)
	oldCanonical, _ := canonicalForTest(t, oldConfig)
	candidate, err := ParseConfigPayload(payloadForTest(t, json.Number("1"), map[string]any{"marker": "new"}))
	if err != nil {
		t.Fatal(err)
	}
	supervisor.validateConfig = func(context.Context, string, string) error {
		// Renaming the state temp file onto a directory fails after the
		// candidate has successfully passed its real startup grace period.
		return os.Mkdir(supervisor.statePath, 0700)
	}
	if _, err := supervisor.Apply(context.Background(), candidate); err == nil || !strings.Contains(err.Error(), "persist applied config state") {
		t.Fatalf("Apply() error = %v, want state activation failure", err)
	}
	if got := readTestFile(t, supervisor.configPath); string(got) != string(oldCanonical) {
		t.Fatalf("previous active config was not restored: %s", got)
	}
	if _, err := os.Stat(supervisor.statePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("state path was not rolled back, stat error = %v", err)
	}
	waitForCondition(t, func() bool { return lineCount(filepath.Join(dir, "starts")) == 3 }, "old XRay restart after activation failure")
	if got := readTestFile(t, filepath.Join(dir, "active-during-candidate")); string(got) != string(oldCanonical) {
		t.Fatalf("active config changed before proven candidate startup: %s", got)
	}
}

func TestSupervisorRejectsOlderConfigAfterNewerValidationFailure(t *testing.T) {
	activeConfig := map[string]any{"marker": "revision-1"}
	supervisor := newFakeSupervisor(t, activeConfig, true)
	dir := filepath.Dir(supervisor.configPath)
	activeCanonical, _ := canonicalForTest(t, activeConfig)
	revision1, err := ParseConfigPayload(payloadForTest(t, json.Number("1"), activeConfig))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := supervisor.Apply(context.Background(), revision1); err != nil {
		t.Fatal(err)
	}
	assertAppliedState(t, supervisor.statePath, 1, revision1.Hash)

	supervisor.mu.Lock()
	runningChild := supervisor.child
	supervisor.mu.Unlock()
	if runningChild == nil {
		t.Fatal("XRay child is not running")
	}
	revision2, err := ParseConfigPayload(payloadForTest(t, json.Number("2"), map[string]any{"marker": "revision-2"}))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fail-test"), []byte("1"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := supervisor.Apply(context.Background(), revision2); err == nil {
		t.Fatal("expected revision 2 validation failure")
	}
	if err := os.Remove(filepath.Join(dir, "fail-test")); err != nil {
		t.Fatal(err)
	}
	conflictingRevision2, err := ParseConfigPayload(payloadForTest(t, json.Number("2"), map[string]any{"marker": "conflict"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := supervisor.Apply(context.Background(), conflictingRevision2); err == nil || !strings.Contains(err.Error(), "conflicting config hash") {
		t.Fatalf("conflicting Apply() error = %v, want same-revision hash rejection", err)
	}

	if _, err := supervisor.Apply(context.Background(), revision1); err == nil || !strings.Contains(err.Error(), "stale config revision") {
		t.Fatalf("older Apply() error = %v, want stale revision rejection", err)
	}
	if got := readTestFile(t, supervisor.configPath); string(got) != string(activeCanonical) {
		t.Fatalf("older config replaced active config: %s", got)
	}
	assertAppliedState(t, supervisor.statePath, 1, revision1.Hash)
	supervisor.mu.Lock()
	currentChild := supervisor.child
	supervisor.mu.Unlock()
	if currentChild != runningChild || currentChild.cmd.Process.Pid != runningChild.cmd.Process.Pid {
		t.Fatal("failed revision 2 or rejected revision 1 restarted XRay")
	}
	select {
	case <-currentChild.done:
		t.Fatal("original XRay process is not running")
	default:
	}
	if got := lineCount(filepath.Join(dir, "starts")); got != 1 {
		t.Fatalf("XRay starts = %d, want 1", got)
	}
}

func TestSupervisorSharedConfigModeDoesNotStartProcess(t *testing.T) {
	supervisor := newFakeSupervisor(t, nil, false)
	dir := filepath.Dir(supervisor.configPath)
	parsed, err := ParseConfigPayload(payloadForTest(t, json.Number("4"), map[string]any{"marker": "sidecar"}))
	if err != nil {
		t.Fatal(err)
	}
	result, err := supervisor.Apply(context.Background(), parsed)
	if err != nil {
		t.Fatal(err)
	}
	if result.Restarted {
		t.Fatal("shared config mode restarted a child process")
	}
	if got := lineCount(filepath.Join(dir, "starts")); got != 0 {
		t.Fatalf("shared config mode XRay starts = %d", got)
	}
	assertAppliedState(t, supervisor.statePath, 4, parsed.Hash)
}

func TestWriteFileAtomic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "config.json")
	if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if got := readTestFile(t, path); string(got) != "new" {
		t.Fatalf("contents = %q", got)
	}
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".xray-state-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("temporary files left behind: %v", matches)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("mode = %o, want 600", info.Mode().Perm())
	}
}

func assertAppliedState(t *testing.T, path string, revision int64, hash string) {
	t.Helper()
	var state appliedState
	if err := json.Unmarshal(readTestFile(t, path), &state); err != nil {
		t.Fatal(err)
	}
	if state.Revision != revision || state.Hash != hash {
		t.Fatalf("state = %#v, want revision %d hash %s", state, revision, hash)
	}
}

func readTestFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func lineCount(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return 0
	}
	return len(strings.Split(trimmed, "\n"))
}

func waitForCondition(t *testing.T, condition func() bool, description string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", description)
}
