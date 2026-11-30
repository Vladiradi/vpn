package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

const (
	defaultXRayBinary     = "/usr/local/bin/xray"
	defaultXRayConfigPath = "/data/xray/config.json"
)

// SupervisorConfig configures the local XRay child process and its persistent config.
type SupervisorConfig struct {
	Binary             string
	ConfigPath         string
	ManageProcess      bool
	RestartDelay       time.Duration
	StartupGracePeriod time.Duration
	ShutdownTimeout    time.Duration
}

// ApplyResult describes a successfully applied configuration snapshot.
type ApplyResult struct {
	Revision  int64
	Hash      string
	Restarted bool
}

type appliedState struct {
	Revision int64  `json:"revision"`
	Hash     string `json:"hash"`
}

type childProcess struct {
	cmd        *exec.Cmd
	done       chan struct{}
	generation uint64
}

type fileSnapshot struct {
	data   []byte
	exists bool
}

// Supervisor owns exactly one XRay child and serializes configuration changes.
type Supervisor struct {
	binary             string
	configPath         string
	statePath          string
	manageProcess      bool
	restartDelay       time.Duration
	startupGracePeriod time.Duration
	shutdownTimeout    time.Duration
	validateConfig     func(context.Context, string, string) error

	mu         sync.Mutex
	running    bool
	generation uint64
	child      *childProcess
	applied    appliedState
	received   appliedState
}

// NewSupervisor creates an XRay supervisor. With ManageProcess disabled it only
// validates and atomically updates the shared config for the legacy Kubernetes sidecar.
func NewSupervisor(cfg SupervisorConfig) *Supervisor {
	if cfg.Binary == "" {
		cfg.Binary = defaultXRayBinary
	}
	if cfg.ConfigPath == "" {
		cfg.ConfigPath = defaultXRayConfigPath
	}
	if cfg.RestartDelay <= 0 {
		cfg.RestartDelay = time.Second
	}
	if cfg.StartupGracePeriod <= 0 {
		cfg.StartupGracePeriod = 200 * time.Millisecond
	}
	if cfg.ShutdownTimeout <= 0 {
		cfg.ShutdownTimeout = 10 * time.Second
	}
	return &Supervisor{
		binary:             cfg.Binary,
		configPath:         cfg.ConfigPath,
		statePath:          cfg.ConfigPath + ".state.json",
		manageProcess:      cfg.ManageProcess,
		restartDelay:       cfg.RestartDelay,
		startupGracePeriod: cfg.StartupGracePeriod,
		shutdownTimeout:    cfg.ShutdownTimeout,
		validateConfig:     validateConfigFile,
	}
}

// Start loads the last-known-good config, if present, and starts XRay. A missing
// config is normal for a new node: the supervisor stays alive and waits for a push.
func (s *Supervisor) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.running {
		return fmt.Errorf("supervisor already started")
	}
	s.running = true
	s.generation++
	s.loadAppliedStateLocked()
	s.received = s.applied

	if !s.manageProcess {
		log.Printf("xray process management disabled; using shared config %s", s.configPath)
		return nil
	}
	if _, err := os.Stat(s.configPath); err != nil {
		if os.IsNotExist(err) {
			log.Printf("no last-known-good xray config; waiting for panel config")
			return nil
		}
		log.Printf("cannot inspect xray config: %v", err)
		s.scheduleRestartLocked()
		return nil
	}
	if err := s.startXRayLocked(s.configPath); err != nil {
		log.Printf("failed to start xray from last-known-good config: %v", err)
		s.scheduleRestartLocked()
	}
	return nil
}

// Shutdown terminates only the child XRay process and disables automatic restarts.
func (s *Supervisor) Shutdown() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.running = false
	s.generation++
	s.stopXRayLocked()
}

// Apply validates a full snapshot and, when managing XRay, proves that the
// candidate starts before atomically replacing the on-disk last-known-good config.
func (s *Supervisor) Apply(ctx context.Context, cfg ConfigPayload) (ApplyResult, error) {
	result := ApplyResult{Revision: cfg.Revision, Hash: cfg.Hash}
	canonical, err := canonicalConfig(cfg.XRayConfig)
	if err != nil {
		return result, err
	}
	if cfg.Revision <= 0 {
		return result, fmt.Errorf("config revision must be greater than zero")
	}
	if err := validateConfigHash(cfg.Hash, canonical); err != nil {
		return result, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return result, fmt.Errorf("supervisor is not running")
	}
	if s.received.Revision > 0 {
		if cfg.Revision < s.received.Revision {
			return result, fmt.Errorf("stale config revision %d: greatest received revision is %d", cfg.Revision, s.received.Revision)
		}
		if cfg.Revision == s.received.Revision && cfg.Hash != s.received.Hash {
			return result, fmt.Errorf("conflicting config hash for received revision %d", cfg.Revision)
		}
	}
	if cfg.Revision > s.received.Revision {
		s.received = appliedState{Revision: cfg.Revision, Hash: cfg.Hash}
	}
	if err := os.MkdirAll(filepath.Dir(s.configPath), 0750); err != nil {
		return result, fmt.Errorf("create xray config directory: %w", err)
	}

	// The canonical active file is already last-known-good. This also covers a
	// state-file loss after restart and avoids an unnecessary XRay interruption.
	if active, err := os.ReadFile(s.configPath); err == nil && fileSHA256(active) == cfg.Hash {
		if err := writeFileAtomic(s.statePath, mustMarshalState(cfg)); err != nil {
			return result, fmt.Errorf("persist applied config state: %w", err)
		}
		s.applied = appliedState{Revision: cfg.Revision, Hash: cfg.Hash}
		if s.manageProcess && s.child == nil {
			if err := s.startXRayLocked(s.configPath); err != nil {
				s.scheduleRestartLocked()
				return result, fmt.Errorf("start xray with applied config: %w", err)
			}
			result.Restarted = true
		}
		return result, nil
	} else if err != nil && !os.IsNotExist(err) {
		return result, fmt.Errorf("read active xray config: %w", err)
	}

	candidate, err := writeTempFile(filepath.Dir(s.configPath), ".xray-config-*.json", canonical)
	if err != nil {
		return result, fmt.Errorf("write candidate xray config: %w", err)
	}
	candidateExists := true
	defer func() {
		if candidateExists {
			_ = os.Remove(candidate)
		}
	}()

	oldConfig, err := readFileSnapshot(s.configPath)
	if err != nil {
		return result, fmt.Errorf("preserve active xray config: %w", err)
	}
	oldState, err := readFileSnapshot(s.statePath)
	if err != nil {
		return result, fmt.Errorf("preserve applied config state: %w", err)
	}
	oldApplied := s.applied

	if err := s.validateConfig(ctx, s.binary, candidate); err != nil {
		return result, fmt.Errorf("xray config test failed: %w", err)
	}

	if !s.manageProcess {
		if err := os.Rename(candidate, s.configPath); err != nil {
			return result, fmt.Errorf("activate xray config: %w", err)
		}
		candidateExists = false
		if err := syncDirectory(filepath.Dir(s.configPath)); err != nil {
			rollbackErr := s.restoreFilesLocked(oldConfig, oldState)
			return result, errors.Join(fmt.Errorf("sync xray config directory: %w", err), rollbackErr)
		}
		if err := writeFileAtomic(s.statePath, mustMarshalState(cfg)); err != nil {
			rollbackErr := s.restoreFilesLocked(oldConfig, oldState)
			return result, errors.Join(fmt.Errorf("persist applied config state: %w", err), rollbackErr)
		}
		s.applied = appliedState{Revision: cfg.Revision, Hash: cfg.Hash}
		return result, nil
	}

	// Keep the old active file untouched while the candidate proves startup.
	// One generation covers the whole old -> candidate -> recovery/apply cycle,
	// invalidating pending automatic restarts without allowing duplicate children.
	s.generation++
	s.stopXRayLocked()
	if err := s.startXRayLocked(candidate); err != nil {
		recoveryErr := s.restorePreviousXRayLocked(oldConfig, oldState, oldApplied, false)
		return result, errors.Join(fmt.Errorf("start xray with candidate config: %w", err), recoveryErr)
	}
	if err := os.Rename(candidate, s.configPath); err != nil {
		recoveryErr := s.restorePreviousXRayLocked(oldConfig, oldState, oldApplied, false)
		return result, errors.Join(fmt.Errorf("activate xray config: %w", err), recoveryErr)
	}
	candidateExists = false
	if err := syncDirectory(filepath.Dir(s.configPath)); err != nil {
		recoveryErr := s.restorePreviousXRayLocked(oldConfig, oldState, oldApplied, true)
		return result, errors.Join(fmt.Errorf("sync xray config directory: %w", err), recoveryErr)
	}
	if err := writeFileAtomic(s.statePath, mustMarshalState(cfg)); err != nil {
		recoveryErr := s.restorePreviousXRayLocked(oldConfig, oldState, oldApplied, true)
		return result, errors.Join(fmt.Errorf("persist applied config state: %w", err), recoveryErr)
	}
	s.applied = appliedState{Revision: cfg.Revision, Hash: cfg.Hash}
	result.Restarted = true
	return result, nil
}

func (s *Supervisor) loadAppliedStateLocked() {
	s.applied = appliedState{}
	stateData, err := os.ReadFile(s.statePath)
	if err != nil {
		return
	}
	configData, err := os.ReadFile(s.configPath)
	if err != nil {
		return
	}
	var state appliedState
	if json.Unmarshal(stateData, &state) != nil || state.Revision <= 0 || !isLowerSHA256(state.Hash) {
		return
	}
	if fileSHA256(configData) == state.Hash {
		s.applied = state
	}
}

func (s *Supervisor) startXRayLocked(configPath string) error {
	if !s.manageProcess || !s.running || s.child != nil {
		return nil
	}
	cmd := exec.Command(s.binary, "run", "-config", configPath)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	child := &childProcess{cmd: cmd, done: make(chan struct{}), generation: s.generation}
	s.child = child
	go func() {
		_ = cmd.Wait()
		close(child.done)
		s.childExited(child)
	}()

	timer := time.NewTimer(s.startupGracePeriod)
	defer timer.Stop()
	select {
	case <-child.done:
		if s.child == child {
			s.child = nil
		}
		return fmt.Errorf("xray exited during startup")
	case <-timer.C:
	}
	log.Printf("xray started with pid %d", cmd.Process.Pid)
	return nil
}

func (s *Supervisor) restorePreviousXRayLocked(oldConfig, oldState fileSnapshot, oldApplied appliedState, restoreFiles bool) error {
	s.stopXRayLocked()
	var rollbackErr error
	if restoreFiles {
		rollbackErr = s.restoreFilesLocked(oldConfig, oldState)
		if rollbackErr == nil {
			s.applied = oldApplied
		} else {
			s.applied = appliedState{}
		}
	}
	if rollbackErr != nil || !oldConfig.exists {
		return rollbackErr
	}
	if err := s.startXRayLocked(s.configPath); err != nil {
		s.scheduleRestartLocked()
		return fmt.Errorf("restart previous xray: %w", err)
	}
	return nil
}

func (s *Supervisor) stopXRayLocked() {
	child := s.child
	if child == nil {
		return
	}
	s.child = nil

	select {
	case <-child.done:
		return
	default:
	}
	if err := child.cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		log.Printf("failed to signal xray: %v", err)
	}
	timer := time.NewTimer(s.shutdownTimeout)
	defer timer.Stop()
	select {
	case <-child.done:
	case <-timer.C:
		log.Printf("xray did not stop in time; killing pid %d", child.cmd.Process.Pid)
		_ = child.cmd.Process.Kill()
		<-child.done
	}
}

func (s *Supervisor) childExited(child *childProcess) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.child != child {
		return
	}
	s.child = nil
	if s.running && child.generation == s.generation {
		log.Printf("xray exited unexpectedly")
		s.scheduleRestartLocked()
	}
}

func (s *Supervisor) scheduleRestartLocked() {
	if !s.manageProcess || !s.running {
		return
	}
	generation := s.generation
	time.AfterFunc(s.restartDelay, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.running || s.child != nil || generation != s.generation {
			return
		}
		if _, err := os.Stat(s.configPath); err != nil {
			return
		}
		if err := s.startXRayLocked(s.configPath); err != nil {
			log.Printf("failed to restart xray: %v", err)
			s.scheduleRestartLocked()
		}
	})
}

func (s *Supervisor) restoreFilesLocked(config, state fileSnapshot) error {
	var configErr, stateErr error
	if config.exists {
		configErr = writeFileAtomic(s.configPath, config.data)
	} else {
		configErr = os.Remove(s.configPath)
		if os.IsNotExist(configErr) {
			configErr = nil
		}
	}
	if state.exists {
		stateErr = writeFileAtomic(s.statePath, state.data)
	} else {
		stateErr = os.Remove(s.statePath)
		if os.IsNotExist(stateErr) {
			stateErr = nil
		}
	}
	if configErr != nil {
		configErr = fmt.Errorf("restore previous xray config: %w", configErr)
	}
	if stateErr != nil {
		stateErr = fmt.Errorf("restore previous config state: %w", stateErr)
	}
	return errors.Join(configErr, stateErr)
}

func validateConfigFile(ctx context.Context, binary, configPath string) error {
	cmd := exec.CommandContext(ctx, binary, "run", "-test", "-config", configPath)
	// Validator output can contain sensitive values; acknowledgements and logs use
	// only the generic execution error instead of echoing configuration content.
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd.Run()
}

func mustMarshalState(cfg ConfigPayload) []byte {
	data, _ := json.Marshal(appliedState{Revision: cfg.Revision, Hash: cfg.Hash})
	return data
}

func readFileSnapshot(path string) (fileSnapshot, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return fileSnapshot{}, nil
	}
	if err != nil {
		return fileSnapshot{}, err
	}
	return fileSnapshot{data: data, exists: true}, nil
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0750); err != nil {
		return err
	}
	temp, err := writeTempFile(dir, ".xray-state-*", data)
	if err != nil {
		return err
	}
	defer os.Remove(temp)
	if err := os.Rename(temp, path); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func writeTempFile(dir, pattern string, data []byte) (path string, err error) {
	file, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	path = file.Name()
	defer func() {
		if err != nil {
			file.Close()
			os.Remove(path)
		}
	}()
	if err = file.Chmod(0600); err != nil {
		return "", err
	}
	if _, err = file.Write(data); err != nil {
		return "", err
	}
	if err = file.Sync(); err != nil {
		return "", err
	}
	if err = file.Close(); err != nil {
		return "", err
	}
	return path, nil
}

func syncDirectory(dir string) error {
	handle, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer handle.Close()
	return handle.Sync()
}
