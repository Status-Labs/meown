package serve

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

func TestFolders(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	write(t, outside+"/precious", "x")
	free := int64(100 << 30)
	a := &folders{dir: dir, limit: 1 << 20, keep: 30 * 24 * time.Hour, log: slog.New(slog.DiscardHandler),
		free: func(string) int64 { return free }, inUse: map[string]chan struct{}{}}
	add := func(name string, days int) string {
		p := filepath.Join(dir, name)
		write(t, p+"/work/notes.md", "likes tea\n")
		write(t, p+"/work/sub/data", "x")
		write(t, p+"/home/.cache/x", "x")
		os.Symlink(outside, p+"/work/link")
		os.Chmod(p+"/work/sub", 0) // agents can lock us out of folders
		at := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
		os.Chtimes(p, at, at)
		return p
	}
	recent, old, ancient, busy := add("agent-1-conversation-1", 3), add("agent-2-conversation-1", 40), add("agent-3-conversation-1", 400), add("agent-4-conversation-1", 40)
	f, err := a.use(t.Context(), "agent-4-conversation-1")
	if err != nil || f.notes != "likes tea" || f.crowded {
		t.Fatalf("use: %+v %v", f, err)
	}
	a.sweep()
	a.sweep() // the first mustn't make folders look used
	for path, want := range map[string]bool{
		recent + "/work/link": true, recent + "/home": false,
		old + "/work/notes.md": true, old + "/work/sub": false, old + "/work/link": false,
		ancient: false, busy + "/home": true, busy + "/work/link": true, outside + "/precious": true,
	} {
		if exists(path) != want {
			t.Errorf("%s: exists is %v", path, !want)
		}
	}
	// The conversation's next task waits for this one to let go of the folder.
	next := make(chan *folder)
	go func() { n, _ := a.use(t.Context(), "agent-4-conversation-1"); next <- n }()
	select {
	case <-next:
		t.Fatal("two tasks in one folder")
	case <-time.After(50 * time.Millisecond):
	}
	f.release()
	f = <-next
	f.release()
	if exists(busy+"/home") || !exists(busy+"/work/link") {
		t.Error("release should remove only the home")
	}

	// Nearly full: unused files go early, the oldest first, and tasks don't start if that isn't enough.
	free = 1 << 30
	if _, err := a.use(t.Context(), "agent-9-conversation-9"); err == nil || !strings.Contains(err.Error(), "disk space") {
		t.Errorf("started a task on a full disk: %v", err)
	}
	if exists(recent+"/work/link") || !exists(recent+"/work/notes.md") || !exists(busy+"/work/link") {
		t.Error("wrong files removed on a full disk")
	}
	free = 100 << 30

	// Over the limit: the task ends, and the next one can start and clean up.
	f, _ = a.use(t.Context(), "agent-5-conversation-1")
	ended := make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go f.watch(ctx, 10*time.Millisecond, func(err error) { ended <- err })
	write(t, f.path+"/work/big", strings.Repeat("x", 2<<20))
	select {
	case err := <-ended:
		if !strings.Contains(err.Error(), "1 MB") {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("not ended")
	}
	f.release()
	if f, _ = a.use(t.Context(), "agent-5-conversation-1"); !f.crowded || diskUse(f.path) > f.limit {
		t.Errorf("no room to clean up: %+v", f)
	}
}

func TestNotesAreReadSafely(t *testing.T) {
	dir := t.TempDir()
	write(t, dir+"/secret", "secret")
	for name, make := range map[string]func(string) error{
		"none": func(string) error { return nil },
		"link": func(p string) error { return os.Symlink(dir+"/secret", p) },
		"pipe": func(p string) error { return syscall.Mkfifo(p, 0o600) },
	} {
		work := filepath.Join(dir, name)
		os.Mkdir(work, 0o700)
		if err := make(work + "/notes.md"); err != nil {
			t.Fatal(err)
		}
		if s := readNotes(work); s != "" {
			t.Errorf("%s: read %q", name, s)
		}
	}
	write(t, dir+"/long/notes.md", strings.Repeat("é", maxNotes))
	if s := readNotes(dir + "/long"); len(s) > maxNotes+100 || !strings.HasSuffix(s, "shorten this file.]") {
		t.Errorf("long notes: %d bytes", len(s))
	}
}
