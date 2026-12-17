package daemon

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// shortDir is like t.TempDir, but short enough for a unix socket path.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "djs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func startDaemon(t *testing.T, sock string) *Daemon {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	d := NewDaemon(sock)
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- d.AcceptLoop() }()
	t.Cleanup(func() {
		d.Stop()
		if err := <-done; err != nil {
			t.Errorf("AcceptLoop: %v", err)
		}
	})
	return d
}

func canConnect(sock string) bool {
	conn, err := net.Dial("unix", sock)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// systemd removes /run/user/<uid> at logout and creates it again at login.
func TestSocketReturnsAfterRuntimeDirIsRemoved(t *testing.T) {
	runtimeDir := filepath.Join(shortDir(t), "run")
	sock := filepath.Join(runtimeDir, "dajimux", "daemon.sock")
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	d := startDaemon(t, sock)

	for i := 0; i < 2; i++ {
		if err := os.RemoveAll(runtimeDir); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for !canConnect(sock) {
			if time.Now().After(deadline) {
				t.Fatal("socket was not recreated")
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	if info, err := os.Stat(sock); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("socket mode = %v, %v", info.Mode(), err)
	}
	if len(d.Sessions) != 1 {
		t.Errorf("sessions = %d, want the original one", len(d.Sessions))
	}
}

func TestStopKeepsAnotherDaemonsSocket(t *testing.T) {
	sock := filepath.Join(shortDir(t), "d.sock")
	d := startDaemon(t, sock)
	if err := os.Rename(sock, sock+".old"); err != nil {
		t.Fatal(err)
	}
	// Either this listener or the daemon's own recovery may get the path first.
	other, err := net.Listen("unix", sock)
	if err != nil {
		t.Skip("daemon recreated its socket first")
	}
	defer other.Close()
	d.Stop()
	if !canConnect(sock) {
		t.Error("Stop removed a socket it did not create")
	}
}

func TestDefaultSocketPathIgnoresUnusableRuntimeDir(t *testing.T) {
	good := shortDir(t)
	t.Setenv("XDG_RUNTIME_DIR", good)
	if got := DefaultSocketPath(); !strings.HasPrefix(got, good) {
		t.Errorf("got %s, want it under %s", got, good)
	}
	bad := []string{filepath.Join(good, "missing")}
	if os.Getuid() != 0 {
		bad = append(bad, "/") // someone else's directory, as after su
	}
	for _, dir := range bad {
		t.Setenv("XDG_RUNTIME_DIR", dir)
		if got := DefaultSocketPath(); !strings.HasPrefix(got, os.TempDir()) {
			t.Errorf("XDG_RUNTIME_DIR=%s: got %s, want it under %s", dir, got, os.TempDir())
		}
	}
}
