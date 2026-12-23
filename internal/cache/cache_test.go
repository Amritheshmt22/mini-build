package cache

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestKeyIsStableAndContentSensitive(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.txt")
	write(t, input, "hello")

	base, err := Key("cat input.txt", []string{input}, []string{"depkey"})
	if err != nil {
		t.Fatal(err)
	}
	again, err := Key("cat input.txt", []string{input}, []string{"depkey"})
	if err != nil {
		t.Fatal(err)
	}
	if base != again {
		t.Fatal("the same inputs produced different keys")
	}

	write(t, input, "hello world")
	changed, err := Key("cat input.txt", []string{input}, []string{"depkey"})
	if err != nil {
		t.Fatal(err)
	}
	if changed == base {
		t.Fatal("changing the input did not change the key")
	}
}

func TestKeyDependsOnCommandAndDeps(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.txt")
	write(t, input, "x")

	base, _ := Key("cmd1", []string{input}, nil)
	otherCommand, _ := Key("cmd2", []string{input}, nil)
	if base == otherCommand {
		t.Fatal("changing the command did not change the key")
	}

	otherDep, _ := Key("cmd1", []string{input}, []string{"different"})
	if base == otherDep {
		t.Fatal("changing a dependency key did not change the key")
	}
}

func TestKeyIgnoresInputOrder(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, "b.txt")
	write(t, a, "a")
	write(t, b, "b")

	one, _ := Key("cmd", []string{a, b}, nil)
	two, _ := Key("cmd", []string{b, a}, nil)
	if one != two {
		t.Fatal("listing the same inputs in a different order changed the key")
	}
}

func TestMissingInputIsDistinctFromEmpty(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.txt")
	write(t, empty, "")
	missing := filepath.Join(dir, "missing.txt")

	withEmpty, _ := Key("cmd", []string{empty}, nil)
	withMissing, _ := Key("cmd", []string{missing}, nil)
	if withEmpty == withMissing {
		t.Fatal("a missing input hashed the same as an empty one")
	}
}

func TestStoreAndRestore(t *testing.T) {
	dir := t.TempDir()
	c, err := New(filepath.Join(dir, "cache"))
	if err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(dir, "out", "result.txt")
	write(t, out, "built output")

	key, _ := Key("cmd", nil, nil)
	if c.Has(key) {
		t.Fatal("empty cache reports a hit")
	}
	if err := c.Store(key, []string{out}); err != nil {
		t.Fatal(err)
	}
	if !c.Has(key) {
		t.Fatal("stored key is not present")
	}

	// Delete the output, then restore it.
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}
	restored, err := c.Restore(key)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored) != 1 {
		t.Fatalf("restored %d files", len(restored))
	}
	content, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "built output" {
		t.Fatalf("restored content = %q", content)
	}
}

func TestRestoreOfMissingKeyFails(t *testing.T) {
	c, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Restore("deadbeef"); err == nil {
		t.Fatal("restoring a missing key succeeded")
	}
}
