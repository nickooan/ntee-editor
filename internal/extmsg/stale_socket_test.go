package extmsg

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func deadSocket(t *testing.T, socketPath string, age time.Duration) {
	t.Helper()
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	listener.(*net.UnixListener).SetUnlinkOnClose(false)
	listener.Close()
	modified := time.Now().Add(-age)
	if err := os.Chtimes(socketPath, modified, modified); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverStaleSockets(t *testing.T) {
	setup := func(t *testing.T) (project, socketPath string, socketFor func(string) (string, error)) {
		base := shortSocketDir(t)
		project = filepath.Join(base, "project")
		if err := os.MkdirAll(project, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(base, "sockets"), 0o700); err != nil {
			t.Fatal(err)
		}
		socketFor = func(root string) (string, error) {
			return filepath.Join(base, "sockets", filepath.Base(root)+".sock"), nil
		}
		socketPath, _ = socketFor(project)
		return project, socketPath, socketFor
	}

	t.Run("should remove a socket nobody listens on when discovery finds it", func(t *testing.T) {
		project, socketPath, socketFor := setup(t)
		deadSocket(t, socketPath, time.Minute)
		if _, _, err := Discover(project, socketFor); err != ErrNoEditor {
			t.Fatalf("Discover err = %v, want ErrNoEditor", err)
		}
		if _, err := os.Lstat(socketPath); !os.IsNotExist(err) {
			t.Fatalf("stale socket was not removed: %v", err)
		}
	})

	t.Run("should keep a dead socket when it was created moments ago", func(t *testing.T) {
		project, socketPath, socketFor := setup(t)
		deadSocket(t, socketPath, 0)
		Discover(project, socketFor)
		if _, err := os.Lstat(socketPath); err != nil {
			t.Fatalf("a fresh socket must stay for an editor still starting: %v", err)
		}
	})

	t.Run("should keep a live socket when an editor listens on it", func(t *testing.T) {
		project, socketPath, socketFor := setup(t)
		server, err := Listen(socketPath, func(string) string { return "ok" })
		if err != nil {
			t.Fatal(err)
		}
		defer server.Close()
		modified := time.Now().Add(-time.Minute)
		_ = os.Chtimes(socketPath, modified, modified)
		if _, found, err := Discover(project, socketFor); err != nil || found != socketPath {
			t.Fatalf("Discover = %q %v", found, err)
		}
		if _, err := os.Lstat(socketPath); err != nil {
			t.Fatalf("live socket removed: %v", err)
		}
	})

	t.Run("should keep a file that is not a socket when it sits at the socket path", func(t *testing.T) {
		project, socketPath, socketFor := setup(t)
		if err := os.WriteFile(socketPath, []byte("not a socket"), 0o600); err != nil {
			t.Fatal(err)
		}
		modified := time.Now().Add(-time.Minute)
		_ = os.Chtimes(socketPath, modified, modified)
		Discover(project, socketFor)
		if _, err := os.Lstat(socketPath); err != nil {
			t.Fatalf("regular file removed: %v", err)
		}
	})

	t.Run("should let a new editor listen when discovery removed the stale socket", func(t *testing.T) {
		project, socketPath, socketFor := setup(t)
		deadSocket(t, socketPath, time.Minute)
		Discover(project, socketFor)
		server, err := Listen(socketPath, func(string) string { return "ok" })
		if err != nil {
			t.Fatalf("Listen after cleanup: %v", err)
		}
		defer server.Close()
		if _, found, err := Discover(project, socketFor); err != nil || found != socketPath {
			t.Fatalf("Discover = %q %v", found, err)
		}
	})
}
