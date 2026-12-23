// Package cache is the content-addressed store that makes a rebuild cheap.
//
// The key for a target is a hash of everything that can change its output: the
// command text, the contents of every input file, and the cache keys of its
// dependencies. If the key is the same as last time, the outputs are already in
// the cache and the command does not need to run.
//
// This is the whole idea behind every modern build system. The subtle part is
// what goes into the key: hashing timestamps is faster but wrong (a file can
// change without its mtime changing, and a checkout changes every mtime), and
// hashing the command text is what makes editing a build file invalidate the
// right targets.
package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Cache stores outputs under a key.
type Cache struct {
	Dir string
}

// New opens (and creates) a cache directory.
func New(dir string) (*Cache, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return &Cache{Dir: dir}, nil
}

// Key computes the cache key for one target.
//
// depKeys must be in the same order as the target's dependencies so the same
// graph always produces the same key.
func Key(command string, inputPaths []string, depKeys []string) (string, error) {
	h := sha256.New()

	// The command is part of the key: editing it must invalidate the target.
	fmt.Fprintf(h, "command\x00%s\x00", command)

	// Input file contents, in a stable order. A missing input is a distinct
	// state from an empty one, so it is recorded as such rather than skipped.
	sorted := append([]string(nil), inputPaths...)
	sort.Strings(sorted)
	for _, path := range sorted {
		fmt.Fprintf(h, "input\x00%s\x00", path)
		f, err := os.Open(path)
		if err != nil {
			fmt.Fprintf(h, "missing\x00")
			continue
		}
		if _, err := io.Copy(h, f); err != nil {
			f.Close()
			return "", err
		}
		f.Close()
		fmt.Fprintf(h, "\x00")
	}

	// Dependency keys, in the order given, so a change anywhere upstream
	// changes this key too.
	for _, k := range depKeys {
		fmt.Fprintf(h, "dep\x00%s\x00", k)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Has reports whether a key is present.
func (c *Cache) Has(key string) bool {
	info, err := os.Stat(filepath.Join(c.Dir, key))
	return err == nil && info.IsDir()
}

// Store copies a target's outputs into the cache under key.
//
// The outputs are copied, not moved: the build needs them in place, and the
// cache is a second copy that survives a clean. Paths are flattened, with the
// separator replaced, so a key directory is a flat list of files.
func (c *Cache) Store(key string, outputs []string) error {
	dir := filepath.Join(c.Dir, key)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, path := range outputs {
		src, err := os.Open(path)
		if err != nil {
			return fmt.Errorf("output %s: %w", path, err)
		}
		dst, err := os.Create(filepath.Join(dir, flatten(path)))
		if err != nil {
			src.Close()
			return err
		}
		if _, err := io.Copy(dst, src); err != nil {
			src.Close()
			dst.Close()
			return err
		}
		src.Close()
		if err := dst.Close(); err != nil {
			return err
		}
	}
	// A marker file records which paths were stored, so restoring knows where
	// to put them back.
	return os.WriteFile(filepath.Join(dir, "manifest"), []byte(strings.Join(outputs, "\n")), 0o644)
}

// Restore copies a key's outputs back into place.
func (c *Cache) Restore(key string) ([]string, error) {
	dir := filepath.Join(c.Dir, key)
	manifest, err := os.ReadFile(filepath.Join(dir, "manifest"))
	if err != nil {
		return nil, err
	}
	var restored []string
	for _, path := range strings.Split(strings.TrimSpace(string(manifest)), "\n") {
		if path == "" {
			continue
		}
		src, err := os.Open(filepath.Join(dir, flatten(path)))
		if err != nil {
			return restored, err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			src.Close()
			return restored, err
		}
		dst, err := os.Create(path)
		if err != nil {
			src.Close()
			return restored, err
		}
		if _, err := io.Copy(dst, src); err != nil {
			src.Close()
			dst.Close()
			return restored, err
		}
		src.Close()
		if err := dst.Close(); err != nil {
			return restored, err
		}
		restored = append(restored, path)
	}
	return restored, nil
}

// flatten turns a path into a single file name.
func flatten(path string) string {
	return strings.NewReplacer("/", "_", "\\", "_", ":", "_").Replace(path)
}
