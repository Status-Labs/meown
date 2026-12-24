// Package blob stores file contents, on disk or in an S3-compatible bucket (Tigris).
// Keys are paths such as "avatars/abc.jpg"; docs/STORAGE.md describes the layout.
package blob

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var ErrNotFound = errors.New("blob not found")

type Store interface {
	Put(ctx context.Context, key string, r io.Reader) error
	// Open returns the blob for reading; the caller must close it.
	Open(ctx context.Context, key string) (io.ReadSeekCloser, error)
	Delete(ctx context.Context, key string) error
}

// Disk keeps blobs under a directory, at the path the key gives.
type Disk struct{ root string }

func NewDisk(root string) (*Disk, error) {
	if err := os.MkdirAll(root, 0o750); err != nil {
		return nil, err
	}
	return &Disk{root: root}, nil
}

// No segment starts with a dot, so a key can't leave the root or clash with temp files.
var keyRE = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_=.-]*(/[A-Za-z0-9_-][A-Za-z0-9_=.-]*)*$`)

func validKey(key string) bool { return len(key) >= 8 && len(key) <= 200 && keyRE.MatchString(key) }

func (d *Disk) path(key string) (string, error) {
	if !validKey(key) {
		return "", errors.New("invalid blob key")
	}
	if !strings.Contains(key, "/") { // from before keys were paths
		return filepath.Join(d.root, key[:2], key), nil
	}
	return filepath.Join(d.root, filepath.FromSlash(key)), nil
}

func (d *Disk) Put(ctx context.Context, key string, r io.Reader) error {
	p, err := d.path(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return err
	}
	// Write to a temp file and rename, so readers never see a partial blob.
	f, err := os.CreateTemp(filepath.Dir(p), ".up-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), p)
}

func (d *Disk) Open(ctx context.Context, key string) (io.ReadSeekCloser, error) {
	p, err := d.path(key)
	if err != nil {
		return nil, ErrNotFound
	}
	f, err := os.Open(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	return f, err
}

func (d *Disk) Delete(ctx context.Context, key string) error {
	p, err := d.path(key)
	if err != nil {
		return nil
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
