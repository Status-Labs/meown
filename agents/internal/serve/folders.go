package serve

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	notesFile = "notes.md"
	maxNotes  = 16 << 10
	// Below this much free disk, old files go early and new tasks wait for a retry.
	minFree = 5 << 30
	// Notes outlive an agent's other files, but not forever.
	keepNotes = 365 * 24 * time.Hour
)

// folders are where agents keep their files, one for each agent and conversation:
//
//	work/  the agent's /workspace, kept between tasks; notes.md in it is the agent's memory
//	home/  its home, which only lasts for a task
//
// A folder's own modification time says when it was last used. Agents decide what is in work and
// home, so nothing here follows links out of them.
type folders struct {
	dir   string
	limit int64         // bytes for each folder
	keep  time.Duration // how long unused files stay
	log   *slog.Logger
	free  func(dir string) int64

	mu    sync.Mutex
	inUse map[string]chan struct{} // closed on release
}

type folder struct {
	all     *folders
	name    string
	path    string
	limit   int64
	notes   string
	crowded bool // over the limit before the task began
}

// use reserves a folder for a task, until release. The conversation's next task can arrive while
// the last one's container is still closing, so it waits for that.
func (a *folders) use(ctx context.Context, name string) (*folder, error) {
	if a.free(a.dir) < minFree {
		a.sweep()
		if a.free(a.dir) < minFree {
			return nil, errors.New("the agent server is low on disk space; try again later")
		}
	}
	a.mu.Lock()
	for a.inUse[name] != nil {
		busy := a.inUse[name]
		a.mu.Unlock()
		select {
		case <-busy:
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		}
		a.mu.Lock()
	}
	defer a.mu.Unlock()
	f := &folder{all: a, name: name, path: filepath.Join(a.dir, name), limit: a.limit}
	if err := os.MkdirAll(filepath.Join(f.path, "work"), 0o700); err != nil {
		return nil, err
	}
	f.notes = readNotes(filepath.Join(f.path, "work"))
	if used := diskUse(f.path); used > a.limit {
		// Leave room to start, so the agent can clean up.
		f.crowded, f.limit = true, used+a.limit/10
	}
	a.inUse[name] = make(chan struct{})
	return f, nil
}

// watch ends the task if its files take too much space.
func (f *folder) watch(ctx context.Context, every time.Duration, end func(error)) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if diskUse(f.path) > f.limit {
			end(fmt.Errorf("its files took more than the %s it can use", size(f.all.limit)))
			return
		}
		if f.all.free(f.path) < minFree/2 {
			end(errors.New("the agent server ran low on disk space"))
			return
		}
	}
}

// release is called once the agent's container is gone.
func (f *folder) release() {
	if err := removeAll(filepath.Join(f.path, "home")); err != nil {
		f.all.log.Warn("can't remove an agent's home", "folder", f.name, "err", err)
	}
	now := time.Now()
	os.Chtimes(f.path, now, now)
	f.all.mu.Lock()
	close(f.all.inUse[f.name])
	delete(f.all.inUse, f.name)
	f.all.mu.Unlock()
}

// sweep removes what is no longer needed: files unused for a while, and sooner if the disk is
// nearly full, the longest unused first.
func (a *folders) sweep() {
	entries, err := os.ReadDir(a.dir)
	if err != nil {
		return // no tasks yet
	}
	type old struct {
		name string
		used time.Time
	}
	var list []old
	for _, e := range entries {
		if info, err := e.Info(); err == nil && e.IsDir() && strings.HasPrefix(e.Name(), "agent-") {
			list = append(list, old{e.Name(), info.ModTime()})
		}
	}
	slices.SortFunc(list, func(x, y old) int { return x.used.Compare(y.used) })
	for _, o := range list {
		age := time.Since(o.used)
		clear := age > a.keep || age > 24*time.Hour && a.free(a.dir) < minFree
		if err := a.tidy(o.name, clear, age > max(keepNotes, a.keep)); err != nil {
			a.log.Warn("can't clean up an agent's files", "folder", o.name, "err", err)
		}
	}
}

func (a *folders) tidy(name string, clear, forget bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inUse[name] != nil {
		return nil
	}
	path := filepath.Join(a.dir, name)
	if forget {
		return removeAll(path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	// Tidying isn't using.
	defer os.Chtimes(path, info.ModTime(), info.ModTime())
	err = removeAll(filepath.Join(path, "home")) // left by a runner that was killed
	if !clear {
		return err
	}
	work := filepath.Join(path, "work")
	entries, rerr := os.ReadDir(work)
	removed := 0
	for _, e := range entries {
		if e.Name() != notesFile {
			err = errors.Join(err, removeAll(filepath.Join(work, e.Name())))
			removed++
		}
	}
	if removed > 0 {
		a.log.Info("removed an agent's old files", "folder", name)
	}
	return errors.Join(err, rerr)
}

// readNotes returns the agent's notes, or "" if there's nothing usable.
func readNotes(work string) string {
	root, err := os.OpenRoot(work)
	if err != nil {
		return ""
	}
	defer root.Close()
	if info, err := root.Lstat(notesFile); err != nil || !info.Mode().IsRegular() {
		return "" // opening a pipe, say, would wait forever
	}
	f, err := root.Open(notesFile)
	if err != nil {
		return ""
	}
	defer f.Close()
	b := make([]byte, maxNotes+1)
	n, _ := f.Read(b)
	s := strings.TrimSpace(strings.ToValidUTF8(string(b[:min(n, maxNotes)]), ""))
	if n > maxNotes {
		s += "\n[The rest is cut off: shorten this file.]"
	}
	return s
}

// diskUse is how much space a folder takes. It may be changing, so errors are skipped.
func diskUse(dir string) (total int64) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0
	}
	defer root.Close()
	fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrPermission) {
				root.Chmod(path, 0o700) // counted next time
			}
			return nil
		}
		if info, err := d.Info(); err == nil {
			if st, ok := info.Sys().(*syscall.Stat_t); ok {
				total += st.Blocks * 512
			}
		}
		return nil
	})
	return total
}

func freeSpace(dir string) int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 1 << 62 // not a reason to stop working
	}
	return int64(st.Bavail) * st.Bsize
}

// removeAll is os.RemoveAll, for folders whose permissions an agent may have changed too.
func removeAll(path string) error {
	if err := os.RemoveAll(path); err == nil {
		return nil
	}
	filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() && err == nil {
			os.Chmod(p, 0o700)
		}
		return nil
	})
	return os.RemoveAll(path)
}

func size(n int64) string {
	if n >= 1<<30 && n%(1<<30) == 0 {
		return fmt.Sprintf("%d GB", n>>30)
	}
	return fmt.Sprintf("%d MB", n>>20)
}
