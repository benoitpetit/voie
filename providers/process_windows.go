//go:build windows

package providers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// Windows has no Unix process groups; a detached console process and
// taskkill's tree option serve the same purpose here.
func setProcessGroup(cmd *exec.Cmd) {}

func killProcessGroup(pid int) {
	kill := exec.Command("taskkill", "/PID", itoa(pid), "/T", "/F")
	_ = kill.Run()
}

func signalGatewayDaemon(pid int) error {
	return exec.Command("taskkill", "/PID", itoa(pid), "/T").Run()
}

func acquireGatewayFileLock(ctx context.Context, path string) (func(), error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		overlapped := &windows.Overlapped{}
		err = windows.LockFileEx(windows.Handle(file.Fd()),
			windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
			0, 1, 0, overlapped)
		if err == nil {
			return func() {
				_ = windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, overlapped)
				_ = file.Close()
			}, nil
		}
		if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			_ = file.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			_ = file.Close()
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func killProcessesByBinary(binary string) {
	kill := exec.Command("taskkill", "/IM", filepath.Base(binary), "/F")
	_ = kill.Run()
}

func processRunning(pid int) bool {
	if pid <= 0 {
		return false
	}
	output, err := exec.Command("tasklist", "/FI", fmt.Sprintf("PID eq %d", pid), "/FO", "CSV", "/NH").Output()
	return err == nil && strings.Contains(string(output), fmt.Sprintf(`"%d"`, pid))
}

func processMatches(pid int, executable string, _ []string, identity string) bool {
	if !processRunning(pid) || identity == "" {
		return false
	}
	script := fmt.Sprintf("$p=Get-CimInstance Win32_Process -Filter 'ProcessId = %d'; if ($p) { Write-Output $p.ExecutablePath; Write-Output $p.CommandLine }", pid)
	output, err := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script).Output()
	if err != nil {
		return false
	}
	actual := strings.TrimSpace(strings.SplitN(string(output), "\n", 2)[0])
	want, err := filepath.Abs(executable)
	if err != nil {
		return false
	}
	actual, err = filepath.Abs(actual)
	if err != nil || !strings.EqualFold(filepath.Clean(actual), filepath.Clean(want)) {
		return false
	}
	return strings.Contains(string(output), identity)
}
