package providers

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	gatewayDaemonManifestVersion = 1
	gatewayDaemonStartTimeout    = 15 * time.Second
	gatewayDaemonStopTimeout     = 5 * time.Second
	gatewayDaemonLogLimit        = 64 << 10
)

type GatewayDaemonStatus struct {
	Name    string
	Running bool
	Healthy bool
	PID     int
	Detail  string
}

type gatewayDaemonManifest struct {
	Version    int              `json:"version"`
	Name       string           `json:"name"`
	PID        int              `json:"pid"`
	Identity   string           `json:"identity"`
	Ready      bool             `json:"ready,omitempty"`
	Executable string           `json:"executable"`
	Args       []string         `json:"args"`
	Spec       LocalGatewaySpec `json:"spec"`
}

var daemonWorkerCommand = defaultDaemonWorkerCommand

func defaultDaemonWorkerCommand(spec LocalGatewaySpec, identity string) (*exec.Cmd, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return exec.Command(executable, "gateway-daemon-worker", "--name", spec.Name, "--identity", identity), nil
}

func gatewayDaemonStateDir() (string, error) {
	if stateHome := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); stateHome != "" {
		return filepath.Join(stateHome, "voie", "gateways"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home for gateway state: %w", err)
	}
	if home == "" {
		return "", errors.New("user home is unavailable for gateway state")
	}
	if os.PathSeparator == '/' {
		return filepath.Join(home, ".local", "state", "voie", "gateways"), nil
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config for gateway state: %w", err)
	}
	return filepath.Join(configDir, "voie", "gateways"), nil
}

func gatewayDaemonManifestPath(name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("invalid gateway name %q", name)
	}
	for _, char := range name {
		if !(char >= 'a' && char <= 'z') && !(char >= '0' && char <= '9') && char != '-' {
			return "", fmt.Errorf("invalid gateway name %q", name)
		}
	}
	if name[0] == '-' {
		return "", fmt.Errorf("invalid gateway name %q", name)
	}
	dir, err := gatewayDaemonStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name+".json"), nil
}

func gatewayDaemonLogPath(name string) (string, error) {
	manifest, err := gatewayDaemonManifestPath(name)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(manifest, ".json") + ".log", nil
}

func readGatewayDaemonManifest(name string) (gatewayDaemonManifest, string, error) {
	path, err := gatewayDaemonManifestPath(name)
	if err != nil {
		return gatewayDaemonManifest{}, "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return gatewayDaemonManifest{}, path, err
	}
	var manifest gatewayDaemonManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return gatewayDaemonManifest{}, path, fmt.Errorf("read gateway daemon state: %w", err)
	}
	if manifest.Version != gatewayDaemonManifestVersion || manifest.Name != name {
		return gatewayDaemonManifest{}, path, fmt.Errorf("invalid gateway daemon state for %q", name)
	}
	return manifest, path, nil
}

func writeGatewayDaemonManifest(path string, manifest gatewayDaemonManifest) error {
	data, err := json.Marshal(manifest)
	if err != nil {
		return fmt.Errorf("encode gateway daemon state: %w", err)
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".gateway-daemon-*.tmp")
	if err != nil {
		return fmt.Errorf("create gateway daemon state: %w", err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err := temp.Chmod(0o600); err != nil {
		temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return fmt.Errorf("write gateway daemon state: %w", err)
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return fmt.Errorf("sync gateway daemon state: %w", err)
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempPath, path); err != nil {
		return fmt.Errorf("publish gateway daemon state: %w", err)
	}
	return nil
}

func (g *LocalGateway) StartPersistent(ctx context.Context) error {
	if !g.spec.Persistent {
		return fmt.Errorf("gateway %s is not configured for persistent management", g.spec.Name)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	lock, err := acquireGatewayDaemonLock(ctx, g.spec.Name)
	if err != nil {
		return err
	}
	defer lock()

	path, err := gatewayDaemonManifestPath(g.spec.Name)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create gateway daemon directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("protect gateway daemon directory: %w", err)
	}
	if g.spec.Dir != "" {
		info, err := os.Stat(g.spec.Dir)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("gateway %s working directory %q is unavailable", g.spec.Name, g.spec.Dir)
		}
	}
	if manifest, _, err := readGatewayDaemonManifest(g.spec.Name); err == nil {
		if processMatches(manifest.PID, manifest.Executable, manifest.Args, manifest.Identity) {
			if manifest.Ready && g.healthy() {
				return nil
			}
			if err := terminateGatewayDaemon(manifest.PID, manifest.Executable, manifest.Args, manifest.Identity); err != nil {
				return fmt.Errorf("gateway %s daemon is unhealthy and could not be restarted: %w", g.spec.Name, err)
			}
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("remove unhealthy gateway state: %w", err)
			}
		} else if processRunning(manifest.PID) {
			return fmt.Errorf("gateway %s port conflicts with a process VOIE does not own", g.spec.Name)
		} else if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove stale gateway daemon state: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if gatewayHasActiveListener(g.spec) {
		return fmt.Errorf("gateway %s port conflict: a listener is active but is not owned by VOIE", g.spec.Name)
	}
	if !g.Available() {
		return fmt.Errorf("gateway %s binary %q is unavailable", g.spec.Name, g.resolveBinary())
	}
	if err := g.ensureConfig(); err != nil {
		return err
	}

	identity, err := newGatewayDaemonIdentity()
	if err != nil {
		return err
	}
	logPath, err := gatewayDaemonLogPath(g.spec.Name)
	if err != nil {
		return err
	}
	if err := resetGatewayDaemonLog(logPath); err != nil {
		return err
	}
	spec := g.spec
	spec.ConfigBody = nil
	spec.LogPath = logPath
	manifest := gatewayDaemonManifest{
		Version:  gatewayDaemonManifestVersion,
		Name:     g.spec.Name,
		Identity: identity,
		Spec:     spec,
	}
	if err := writeGatewayDaemonManifest(path, manifest); err != nil {
		return err
	}

	cmd, err := daemonWorkerCommand(spec, identity)
	if err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("prepare gateway %s daemon: %w", g.spec.Name, err)
	}
	cmd.Stdin = nil
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	setProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("start gateway %s daemon: %w", g.spec.Name, err)
	}
	manifest.PID = cmd.Process.Pid
	manifest.Executable = cmd.Path
	manifest.Args = append([]string(nil), cmd.Args...)
	if err := writeGatewayDaemonManifest(path, manifest); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Process.Release()
		return err
	}
	if err := cmd.Process.Release(); err != nil {
		_ = terminateGatewayDaemon(manifest.PID, manifest.Executable, manifest.Args, manifest.Identity)
		return fmt.Errorf("detach gateway %s daemon: %w", g.spec.Name, err)
	}

	deadline := time.NewTimer(gatewayDaemonStartTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if !processMatches(manifest.PID, manifest.Executable, manifest.Args, manifest.Identity) {
			_ = os.Remove(path)
			return fmt.Errorf("gateway %s daemon exited during startup; inspect %s", g.spec.Name, logPath)
		}
		latest, _, stateErr := readGatewayDaemonManifest(g.spec.Name)
		if stateErr == nil && latest.Ready && g.healthy() {
			return nil
		}
		select {
		case <-ctx.Done():
			if err := terminateGatewayDaemon(manifest.PID, manifest.Executable, manifest.Args, manifest.Identity); err != nil {
				return fmt.Errorf("%w; gateway cleanup failed and state was retained: %v", ctx.Err(), err)
			}
			_ = os.Remove(path)
			return ctx.Err()
		case <-deadline.C:
			if err := terminateGatewayDaemon(manifest.PID, manifest.Executable, manifest.Args, manifest.Identity); err != nil {
				return fmt.Errorf("gateway %s startup timed out and cleanup failed; state was retained: %w", g.spec.Name, err)
			}
			_ = os.Remove(path)
			return fmt.Errorf("gateway %s did not become healthy within %s; inspect %s", g.spec.Name, gatewayDaemonStartTimeout, logPath)
		case <-ticker.C:
		}
	}
}

func (g *LocalGateway) PersistentStatus() (GatewayDaemonStatus, error) {
	status := GatewayDaemonStatus{Name: g.spec.Name, Detail: "not started"}
	manifest, _, err := readGatewayDaemonManifest(g.spec.Name)
	if os.IsNotExist(err) {
		if gatewayHasActiveListener(g.spec) {
			status.Detail = "port conflict: listener active but not owned by VOIE"
		}
		return status, nil
	}
	if err != nil {
		return status, err
	}
	status.PID = manifest.PID
	if !processMatches(manifest.PID, manifest.Executable, manifest.Args, manifest.Identity) {
		status.Detail = "stale daemon state"
		if gatewayHasActiveListener(g.spec) {
			status.Detail += "; port conflict: listener active but not owned by VOIE"
		}
		return status, nil
	}
	status.Running = true
	if !manifest.Ready {
		status.Detail = "supervisor has no healthy owned gateway process"
		return status, nil
	}
	status.Healthy = g.healthy()
	if status.Healthy {
		status.Detail = "healthy"
	} else {
		status.Detail = "process running; health check failed"
	}
	return status, nil
}

func (g *LocalGateway) StopPersistent(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	lock, err := acquireGatewayDaemonLock(ctx, g.spec.Name)
	if err != nil {
		return err
	}
	defer lock()
	manifest, path, err := readGatewayDaemonManifest(g.spec.Name)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if processRunning(manifest.PID) && !processMatches(manifest.PID, manifest.Executable, manifest.Args, manifest.Identity) {
		return fmt.Errorf("refusing to stop gateway %s: PID %d is not the recorded VOIE daemon", g.spec.Name, manifest.PID)
	}
	if processMatches(manifest.PID, manifest.Executable, manifest.Args, manifest.Identity) {
		if err := terminateGatewayDaemon(manifest.PID, manifest.Executable, manifest.Args, manifest.Identity); err != nil {
			return err
		}
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove gateway daemon state: %w", err)
	}
	return nil
}

func (g *LocalGateway) EnsurePersistentWorker(ctx context.Context, identity string) error {
	manifest, _, err := readGatewayDaemonManifest(g.spec.Name)
	if err != nil {
		return err
	}
	if identity == "" || identity != manifest.Identity {
		return fmt.Errorf("gateway daemon identity mismatch for %s", g.spec.Name)
	}
	spec := manifest.Spec
	spec.Persistent = false
	spec.RequireOwnProcess = true
	worker := NewLocalGateway(spec)
	if err := worker.Ensure(ctx); err != nil {
		return err
	}
	gatewayMu.Lock()
	running := gatewayProcess[spec.Name]
	gatewayMu.Unlock()
	if running == nil {
		return fmt.Errorf("gateway %s process exited before supervision began", spec.Name)
	}
	if err := setGatewayDaemonReady(spec.Name, identity, true); err != nil {
		ShutdownGateways()
		return err
	}
	select {
	case <-ctx.Done():
		_ = setGatewayDaemonReady(spec.Name, identity, false)
		ShutdownGateways()
		return nil
	case <-running.done:
		_ = setGatewayDaemonReady(spec.Name, identity, false)
		killProcessGroup(running.cmd.Process.Pid)
		return fmt.Errorf("gateway %s process exited", spec.Name)
	}
}

func setGatewayDaemonReady(name, identity string, ready bool) error {
	manifest, path, err := readGatewayDaemonManifest(name)
	if err != nil {
		return err
	}
	if identity == "" || manifest.Identity != identity {
		return fmt.Errorf("gateway daemon identity mismatch for %s", name)
	}
	manifest.Ready = ready
	return writeGatewayDaemonManifest(path, manifest)
}

func newGatewayDaemonIdentity() (string, error) {
	value := make([]byte, 18)
	if _, err := rand.Read(value); err != nil {
		return "", fmt.Errorf("create gateway daemon identity: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}

func manifestLogPath(name string) string {
	path, _ := gatewayDaemonLogPath(name)
	return path
}

func gatewayListenerActive(baseURL string) bool {
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" {
		return false
	}
	conn, err := net.DialTimeout("tcp", parsed.Host, 150*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func gatewayHasActiveListener(spec LocalGatewaySpec) bool {
	if gatewayListenerActive(spec.BaseURL) {
		return true
	}
	for _, port := range spec.ListenerPorts {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 150*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return true
		}
	}
	return false
}

func resetGatewayDaemonLog(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create gateway daemon log directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create gateway daemon log: %w", err)
	}
	if err := file.Close(); err != nil {
		return err
	}
	return nil
}

type boundedGatewayLog struct {
	mu        sync.Mutex
	file      *os.File
	remaining int64
}

func openBoundedGatewayLog(path string) (*boundedGatewayLog, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create gateway log directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open gateway log: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	size := info.Size()
	if size >= gatewayDaemonLogLimit {
		if err := file.Truncate(0); err != nil {
			file.Close()
			return nil, err
		}
		size = 0
	}
	return &boundedGatewayLog{file: file, remaining: gatewayDaemonLogLimit - size}, nil
}

func (w *boundedGatewayLog) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.remaining <= 0 {
		return len(data), nil
	}
	write := data
	if int64(len(write)) > w.remaining {
		write = write[:w.remaining]
	}
	n, err := w.file.Write(write)
	w.remaining -= int64(n)
	if err != nil {
		return n, err
	}
	if n != len(write) {
		return n, io.ErrShortWrite
	}
	return len(data), nil
}

func (w *boundedGatewayLog) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.file.Close()
}

func acquireGatewayDaemonLock(ctx context.Context, name string) (func(), error) {
	stateDir, err := gatewayDaemonStateDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("create gateway daemon directory: %w", err)
	}
	if err := os.Chmod(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("protect gateway daemon directory: %w", err)
	}
	lockPath := filepath.Join(stateDir, name+".lock")
	return acquireGatewayFileLock(ctx, lockPath)
}

func RunGatewayDaemonWorker(ctx context.Context, name, identity string) error {
	deadline := time.Now().Add(5 * time.Second)
	var manifest gatewayDaemonManifest
	for {
		var err error
		manifest, _, err = readGatewayDaemonManifest(name)
		if err != nil {
			return err
		}
		if manifest.Identity != identity {
			return fmt.Errorf("gateway daemon identity mismatch for %s", name)
		}
		if manifest.PID > 0 && manifest.Executable != "" {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("gateway daemon metadata was not initialized for %s", name)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	gateway := NewLocalGateway(manifest.Spec)
	return gateway.EnsurePersistentWorker(ctx, identity)
}

func terminateGatewayDaemon(pid int, executable string, args []string, identity string) error {
	if !processMatches(pid, executable, args, identity) {
		return fmt.Errorf("refusing to signal unverified gateway daemon PID %d", pid)
	}
	signalErr := signalGatewayDaemon(pid)
	if signalErr != nil && !processRunning(pid) {
		return nil
	}
	deadline := time.Now().Add(gatewayDaemonStopTimeout)
	for time.Now().Before(deadline) {
		if !processMatches(pid, executable, args, identity) {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !processMatches(pid, executable, args, identity) {
		return nil
	}
	killProcessGroup(pid)
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if !processMatches(pid, executable, args, identity) {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	if signalErr != nil {
		return fmt.Errorf("gateway daemon PID %d did not stop after signal error %v", pid, signalErr)
	}
	return fmt.Errorf("gateway daemon PID %d did not stop", pid)
}
