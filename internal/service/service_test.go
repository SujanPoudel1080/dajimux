package service

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNewServiceManager(t *testing.T) {
	mgr, err := NewServiceManager()
	if err != nil {
		t.Fatalf("NewServiceManager error: %v", err)
	}
	if mgr.BinaryPath == "" {
		t.Errorf("expected non-empty binary path")
	}
}

func TestServiceManagerPaths(t *testing.T) {
	mgr := &ServiceManager{BinaryPath: "/usr/local/bin/dajimux"}

	if runtime.GOOS == "darwin" {
		plist, err := mgr.darwinPlistPath()
		if err != nil {
			t.Fatalf("darwinPlistPath error: %v", err)
		}
		if !strings.HasSuffix(plist, "Library/LaunchAgents/com.sujanpoudel.dajimux.plist") {
			t.Errorf("unexpected plist path: %s", plist)
		}
	} else if runtime.GOOS == "linux" {
		unit, err := mgr.linuxUnitPath()
		if err != nil {
			t.Fatalf("linuxUnitPath error: %v", err)
		}
		if !strings.HasSuffix(unit, ".config/systemd/user/dajimux.service") {
			t.Errorf("unexpected unit path: %s", unit)
		}
	}
}

// fakeSystemctl puts a script named systemctl first in PATH.
func fakeSystemctl(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("HOME", dir)
}

func TestInstallLinuxReportsSystemdErrors(t *testing.T) {
	fakeSystemctl(t, "echo 'Failed to connect to bus: No medium found' >&2; exit 1\n")
	mgr := &ServiceManager{BinaryPath: "/usr/bin/dajimux"}
	if _, err := mgr.installLinux(); err == nil || !strings.Contains(err.Error(), "Failed to connect to bus") {
		t.Errorf("err = %v, want systemd's message", err)
	}
}

func TestInstallLinuxQuotesBinaryPath(t *testing.T) {
	fakeSystemctl(t, "exit 0\n")
	mgr := &ServiceManager{BinaryPath: "/home/a b/100%/dajimux"}
	path, err := mgr.installLinux()
	if err != nil {
		t.Fatal(err)
	}
	unit, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := `ExecStart="/home/a b/100%%/dajimux" daemon`; !strings.Contains(string(unit), want) {
		t.Errorf("unit does not contain %s:\n%s", want, unit)
	}
}
