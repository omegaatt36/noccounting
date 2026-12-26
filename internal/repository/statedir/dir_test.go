package statedir_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/omegaatt36/noccounting/internal/repository/statedir"
)

func openDir(t *testing.T, path string) *statedir.Dir {
	t.Helper()
	dir, err := statedir.Open(path)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = dir.Close() })
	return dir
}

func TestDir_KeepsAFileForTheNextProcess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not", "there", "yet")
	first := openDir(t, path)
	for _, content := range []string{"a longer first version", "second"} {
		if err := first.Write("receipt", []byte(content)); err != nil {
			t.Fatalf("Write() error = %v", err)
		}
	}

	next := openDir(t, path)

	got, err := fs.ReadFile(next.FS(), "receipt")
	if err != nil || string(got) != "second" {
		t.Errorf("read %q, %v; want the last version", got, err)
	}
	entries, err := fs.ReadDir(next.FS(), ".")
	if err != nil || len(entries) != 1 {
		t.Errorf("the directory holds %v, %v; want the one file", entries, err)
	}
}

func TestDir_IsPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	dir := openDir(t, path)
	if err := dir.Write("receipt", []byte("x")); err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]fs.FileMode{path: 0o700, filepath.Join(path, "receipt"): 0o600} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s has mode %o, want %o", name, got, want)
		}
	}
}

func TestDir_RemoveIsDoneOnce(t *testing.T) {
	dir := openDir(t, t.TempDir())
	if err := dir.Write("receipt", []byte("x")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := dir.Remove("receipt"); err != nil {
			t.Fatalf("Remove() error = %v", err)
		}
	}
	if _, err := fs.Stat(dir.FS(), "receipt"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stat() error = %v, want the file gone", err)
	}
}

func TestDir_StaysInItsDirectory(t *testing.T) {
	dir := openDir(t, filepath.Join(t.TempDir(), "state"))
	if err := dir.Write("../outside", []byte("x")); err == nil {
		t.Error("wrote outside the state directory")
	}
}

func TestOpen_RefusesADirectoryItCannotUse(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := statedir.Open(file); err == nil {
		t.Error("opened a file as the state directory")
	}

	readOnly := filepath.Join(t.TempDir(), "read-only")
	if err := os.Mkdir(readOnly, 0o500); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		t.Skip("root writes to a read-only directory")
	}
	if _, err := statedir.Open(readOnly); err == nil {
		t.Error("opened a directory it cannot write to")
	}
}
