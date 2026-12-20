//go:build windows

package installer

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestZipUpdateRechecksDigestAfterEditorExit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "payload.zip")
	digest := writeUpdateArchive(t, path, map[string]string{"version": "verified"})
	child := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "$null = [Console]::ReadLine()")
	configureCommandForPlatform(child)
	input, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer child.Process.Kill()
	defer input.Close()
	go func() { _ = child.Wait() }()
	done := make(chan error, 1)
	go func() {
		done <- ProcessZipUpdateWithChecksum(path, dir, child.Process.Pid, digest)
	}()
	select {
	case err := <-done:
		t.Fatalf("processed ZIP before editor exit: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	writeUpdateArchive(t, path, map[string]string{"version": "replacement"})
	if err := input.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
			t.Fatalf("replaced ZIP was not rejected by digest check: %v", err)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("unexpected failed-archive cleanup: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ZIP update did not resume")
	}
}

func TestZipUpdateContinuesAfterWaitedProcessExits(t *testing.T) {
	child := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "Start-Sleep -Milliseconds 200")
	configureCommandForPlatform(child)
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer child.Process.Kill()
	go func() { _ = child.Wait() }()
	done := make(chan error, 1)
	go func() {
		done <- ProcessZipUpdate(filepath.Join(t.TempDir(), "missing.zip"), "unused.uproject", child.Process.Pid)
	}()
	select {
	case err := <-done:
		if isProcessRunning(child.Process.Pid) {
			t.Fatal("ZIP update continued before the target process exited")
		}
		if err == nil || !strings.Contains(err.Error(), "failed to extract zip") {
			t.Fatalf("did not continue to package validation: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ZIP update kept waiting after the target process exited")
	}
}
