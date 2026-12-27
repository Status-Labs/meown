package runner

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// cgroup holds one task's processes and enforces its limits. Rootless gVisor can't set limits
// itself, so the runner does: systemd gives it a part of the cgroup tree (Delegate=yes), with the
// runner in a group of its own there (DelegateSubgroup=).
type cgroup struct{ dir string }

func newCgroup(name, memory, cpus string) (*cgroup, error) {
	mem, err := parseBytes(memory)
	if err != nil {
		return nil, err
	}
	cpu, err := strconv.ParseFloat(cpus, 64)
	if err != nil || cpu < 0.01 {
		return nil, fmt.Errorf("bad CPU limit %q", cpus)
	}
	self, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return nil, err
	}
	path, ok := strings.CutPrefix(strings.TrimSpace(string(self)), "0::/")
	if !ok || strings.Contains(path, "\n") {
		return nil, errors.New("task limits need cgroup v2")
	}
	parent := filepath.Dir(filepath.Join("/sys/fs/cgroup", path))
	if err := os.WriteFile(filepath.Join(parent, "cgroup.subtree_control"), []byte("+memory +cpu +pids"), 0); err != nil {
		return nil, fmt.Errorf("task limits need a systemd service with Delegate=yes and DelegateSubgroup=: %w", err)
	}
	c := &cgroup{dir: filepath.Join(parent, name)}
	if err := os.Mkdir(c.dir, 0o755); err != nil {
		return nil, err
	}
	for file, v := range map[string]string{
		"memory.max":       strconv.FormatInt(mem, 10),
		"memory.swap.max":  "0",
		"memory.oom.group": "1", // out of memory ends the whole task, not a random part of it
		"cpu.max":          fmt.Sprintf("%d 100000", int(cpu*100000)),
		"pids.max":         "4096", // gVisor's own threads count too
	} {
		if err := os.WriteFile(filepath.Join(c.dir, file), []byte(v), 0); err != nil {
			c.remove()
			return nil, err
		}
	}
	return c, nil
}

// attach makes a command start inside the cgroup. Close the file once it has started.
func (c *cgroup) attach() (*syscall.SysProcAttr, *os.File, error) {
	f, err := os.Open(c.dir)
	if err != nil {
		return nil, nil, err
	}
	return &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: int(f.Fd())}, f, nil
}

// outOfMemory reports whether the task was ended for using too much memory.
func (c *cgroup) outOfMemory() bool {
	b, _ := os.ReadFile(filepath.Join(c.dir, "memory.events"))
	for line := range strings.Lines(string(b)) {
		if n, ok := strings.CutPrefix(strings.TrimSpace(line), "oom_kill "); ok {
			return n != "0"
		}
	}
	return false
}

// remove ends whatever is left in the cgroup and deletes it.
func (c *cgroup) remove() error {
	os.WriteFile(filepath.Join(c.dir, "cgroup.kill"), []byte("1"), 0)
	var err error
	for range 50 {
		if err = os.Remove(c.dir); err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return err
}

// parseBytes reads a size like podman's: 1500m, 2g.
func parseBytes(s string) (int64, error) {
	num, shift := strings.ToLower(s), 0
	if num != "" {
		if i := strings.IndexByte("bkmgt", num[len(num)-1]); i >= 0 {
			num, shift = num[:len(num)-1], 10*i
		}
	}
	n, err := strconv.ParseInt(num, 10, 64)
	if err != nil || n <= 0 || n > 1<<20 && shift >= 40 {
		return 0, fmt.Errorf("bad memory limit %q", s)
	}
	return n << shift, nil
}
