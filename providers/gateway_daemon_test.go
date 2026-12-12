package providers

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var gatewayDaemonTestID = flag.String("gateway-daemon-test-id", "", "gateway daemon helper identity")

func TestGatewayDaemonSupervisorProcess(t *testing.T) {
	if os.Getenv("VOIE_GATEWAY_DAEMON_SUPERVISOR_TEST") != "1" {
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := RunGatewayDaemonWorker(ctx,
		os.Getenv("VOIE_GATEWAY_DAEMON_SUPERVISOR_NAME"),
		os.Getenv("VOIE_GATEWAY_DAEMON_SUPERVISOR_IDENTITY")); err != nil {
		t.Fatal(err)
	}
}

func TestGatewayDaemonWorker(t *testing.T) {
	if os.Getenv("VOIE_GATEWAY_DAEMON_TEST_WORKER") != "1" {
		return
	}
	if *gatewayDaemonTestID == "" {
		t.Fatal("missing worker identity")
	}
	address := os.Getenv("VOIE_GATEWAY_DAEMON_TEST_ADDRESS")
	marker := os.Getenv("VOIE_GATEWAY_DAEMON_TEST_MARKER")
	if marker != "" {
		file, err := os.OpenFile(marker, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = file.WriteString(*gatewayDaemonTestID + "\n")
		_ = file.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"service":"test-gateway"}`))
	})
	server := &http.Server{Addr: address, Handler: mux}
	if os.Getenv("VOIE_GATEWAY_DAEMON_TEST_EXIT_AFTER") != "" {
		time.AfterFunc(300*time.Millisecond, func() { os.Exit(1) })
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		t.Fatal(err)
	}
}

func TestGatewayDaemonLogStaysWithinConfiguredLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.log")
	log, err := openBoundedGatewayLog(path)
	if err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte("x"), gatewayDaemonLogLimit*4)
	if n, err := log.Write(payload); err != nil || n != len(payload) {
		t.Fatalf("Write() = %d, %v; want %d bytes accepted", n, err, len(payload))
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > gatewayDaemonLogLimit {
		t.Fatalf("log size = %d, want at most %d", info.Size(), gatewayDaemonLogLimit)
	}
}

func TestGatewayDaemonStartStatusAndStop(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	spec, address, port := daemonTestSpec(t, "daemon-lifecycle")
	configureDaemonTestWorker(t, "")
	gateway := NewLocalGateway(spec)

	if err := gateway.StartPersistent(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gateway.StopPersistent(context.Background()) })
	status, err := gateway.PersistentStatus()
	if err != nil {
		t.Fatal(err)
	}
	if !status.Running || !status.Healthy || status.PID <= 0 {
		t.Fatalf("status = %#v, want running and healthy daemon", status)
	}
	if !getTestGateway(address) {
		t.Fatal("gateway did not survive StartPersistent returning")
	}
	ShutdownGateways()
	if !getTestGateway(address) {
		t.Fatal("persistent gateway was stopped by process-scoped ShutdownGateways")
	}

	if err := gateway.StopPersistent(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for getTestGateway(address) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if getTestGateway(address) {
		t.Fatal("gateway still responds after StopPersistent")
	}
	status, err = gateway.PersistentStatus()
	if err != nil {
		t.Fatal(err)
	}
	if status.Running {
		t.Fatalf("status after stop = %#v, want stopped", status)
	}
	if port == 0 {
		t.Fatal("test port was not selected")
	}
}

func TestGatewayDaemonSupervisorExitsWhenGatewayChildExits(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	spec, _, _ := daemonTestSpec(t, "daemon-child-exits")
	configureDaemonTestWorker(t, "")
	previous := daemonWorkerCommand
	daemonWorkerCommand = func(spec LocalGatewaySpec, identity string) (*exec.Cmd, error) {
		cmd, err := previous(spec, identity)
		if err == nil {
			cmd.Env = append(cmd.Env, "VOIE_GATEWAY_DAEMON_TEST_EXIT_AFTER=1")
		}
		return cmd, err
	}
	t.Cleanup(func() { daemonWorkerCommand = previous })
	gateway := NewLocalGateway(spec)
	if err := gateway.StartPersistent(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		status, err := gateway.PersistentStatus()
		if err != nil {
			t.Fatal(err)
		}
		if !status.Running {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("supervisor stayed running after its gateway child exited")
}

func TestGatewayDaemonRefusesForeignListener(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"service":"foreign"}`))
	}))
	defer server.Close()
	spec := LocalGatewaySpec{
		Name:       "daemon-foreign",
		Binary:     "/not/used",
		BaseURL:    server.URL,
		HealthPath: "/health",
		HealthBody: `"service":"voie-bridge"`,
		Persistent: true,
	}
	gateway := NewLocalGateway(spec)
	if err := gateway.StartPersistent(context.Background()); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("StartPersistent error = %v, want a port conflict", err)
	}
	resp, err := http.Get(server.URL + "/health")
	if err != nil {
		t.Fatalf("foreign listener was terminated: %v", err)
	}
	resp.Body.Close()
}

func TestGatewayDaemonChecksSecondaryListenerAndStatusConflict(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "state"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	_, portText, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	spec, _, _ := daemonTestSpec(t, "daemon-secondary-conflict")
	spec.ListenerPorts = []int{port}
	gateway := NewLocalGateway(spec)
	if err := gateway.StartPersistent(context.Background()); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("StartPersistent error = %v, want secondary-port conflict", err)
	}
	status, err := gateway.PersistentStatus()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(status.Detail, "conflict") {
		t.Fatalf("status detail = %q, want conflict", status.Detail)
	}
}

func TestGatewayDaemonRequiresConfiguredWorkingDirectory(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "state"))
	spec, _, _ := daemonTestSpec(t, "daemon-missing-dir")
	spec.Dir = filepath.Join(t.TempDir(), "not-installed")
	gateway := NewLocalGateway(spec)
	if err := gateway.StartPersistent(context.Background()); err == nil || !strings.Contains(err.Error(), "directory") {
		t.Fatalf("StartPersistent error = %v, want missing working-directory error", err)
	}
}

func TestGatewayDaemonReportsExitedWorkerAsStopped(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	spec, _, _ := daemonTestSpec(t, "daemon-stale")
	gateway := NewLocalGateway(spec)
	manifest, err := gatewayDaemonManifestPath(spec.Name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(manifest), 0o700); err != nil {
		t.Fatal(err)
	}
	data := []byte(fmt.Sprintf(`{"version":1,"name":%q,"pid":99999999,"identity":"exited-worker"}`, spec.Name))
	if err := os.WriteFile(manifest, data, 0o600); err != nil {
		t.Fatal(err)
	}
	status, err := gateway.PersistentStatus()
	if err != nil {
		t.Fatal(err)
	}
	if status.Running {
		t.Fatalf("status = %#v, exited worker was reported running", status)
	}
}

func TestGatewayDaemonRefusesToStopReusedLivePID(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "state"))
	spec, _, _ := daemonTestSpec(t, "daemon-reused-live-pid")
	gateway := NewLocalGateway(spec)
	manifest, err := gatewayDaemonManifestPath(spec.Name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(manifest), 0o700); err != nil {
		t.Fatal(err)
	}
	data := []byte(fmt.Sprintf(`{"version":1,"name":%q,"pid":%d,"identity":"not-this-process"}`, spec.Name, os.Getpid()))
	if err := os.WriteFile(manifest, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := gateway.StopPersistent(context.Background()); err == nil {
		t.Fatal("StopPersistent accepted a live PID with a different process identity")
	}
	if !processRunning(os.Getpid()) {
		t.Fatal("the current process is no longer running")
	}
	if _, err := os.Stat(manifest); err != nil {
		t.Fatalf("refused stop removed metadata: %v", err)
	}
}

func TestGatewayDaemonConcurrentStartCreatesOneWorker(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	marker := filepath.Join(t.TempDir(), "started")
	spec, _, _ := daemonTestSpec(t, "daemon-concurrent")
	configureDaemonTestWorker(t, marker)
	gateway := NewLocalGateway(spec)

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- gateway.StartPersistent(context.Background())
		}()
	}
	wg.Wait()
	t.Cleanup(func() { _ = gateway.StopPersistent(context.Background()) })
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Fields(string(data)); len(lines) != 1 {
		t.Fatalf("worker starts = %d, want 1", len(lines))
	}
	if err := gateway.StopPersistent(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestGatewayDaemonStaleManifestDoesNotSignalCurrentProcess(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	spec, _, _ := daemonTestSpec(t, "daemon-reused-pid")
	gateway := NewLocalGateway(spec)
	manifest, err := gatewayDaemonManifestPath(spec.Name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(manifest), 0o700); err != nil {
		t.Fatal(err)
	}
	data := []byte(fmt.Sprintf(`{"version":1,"name":%q,"pid":%d,"identity":"wrong"}`, spec.Name, os.Getpid()))
	if err := os.WriteFile(manifest, data, 0o600); err != nil {
		t.Fatal(err)
	}
	err = gateway.StopPersistent(context.Background())
	if err == nil {
		t.Fatal("StopPersistent accepted reused PID metadata")
	}
}

var (
	daemonTestWorkerMu sync.Mutex
	daemonTestMarker   string
)

func configureDaemonTestWorker(t *testing.T, marker string) {
	t.Helper()
	daemonTestWorkerMu.Lock()
	daemonTestMarker = marker
	daemonTestWorkerMu.Unlock()
	previous := daemonWorkerCommand
	daemonWorkerCommand = func(spec LocalGatewaySpec, identity string) (*exec.Cmd, error) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestGatewayDaemonSupervisorProcess$", "-gateway-daemon-test-id="+identity)
		cmd.Env = append(os.Environ(),
			"VOIE_GATEWAY_DAEMON_SUPERVISOR_TEST=1",
			"VOIE_GATEWAY_DAEMON_SUPERVISOR_NAME="+spec.Name,
			"VOIE_GATEWAY_DAEMON_SUPERVISOR_IDENTITY="+identity)
		daemonTestWorkerMu.Lock()
		if daemonTestMarker != "" {
			cmd.Env = append(cmd.Env, "VOIE_GATEWAY_DAEMON_TEST_MARKER="+daemonTestMarker)
		}
		daemonTestWorkerMu.Unlock()
		return cmd, nil
	}
	t.Cleanup(func() {
		daemonWorkerCommand = previous
		daemonTestWorkerMu.Lock()
		daemonTestMarker = ""
		daemonTestWorkerMu.Unlock()
	})
}

func daemonTestSpec(t *testing.T, name string) (LocalGatewaySpec, string, int) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "state"))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	return LocalGatewaySpec{
		Name:       name,
		Binary:     os.Args[0],
		Args:       []string{"-test.run=^TestGatewayDaemonWorker$", "-gateway-daemon-test-id=child"},
		BaseURL:    "http://" + net.JoinHostPort(host, portText),
		HealthPath: "/health",
		HealthBody: `"service":"test-gateway"`,
		Port:       port,
		Env: map[string]string{
			"VOIE_GATEWAY_DAEMON_TEST_WORKER":  "1",
			"VOIE_GATEWAY_DAEMON_TEST_ADDRESS": address,
		},
		Persistent: true,
	}, address, port
}

func getTestGateway(address string) bool {
	client := &http.Client{Timeout: 200 * time.Millisecond}
	resp, err := client.Get("http://" + address + "/health")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
