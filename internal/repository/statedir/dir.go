// Package statedir keeps the files that must outlive the process in one directory.
package statedir

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

const (
	// Receipts are private, so only the account noccounting runs under reads them.
	dirMode  = 0o700
	fileMode = 0o600
	// partSuffix marks a file whose writing was cut short.
	partSuffix = ".part"
	probeName  = "probe"
)

type Dir struct {
	root *os.Root
}

// Open creates the directory when it is missing. It writes a file to find out
// that the directory is read-only now rather than when the first receipt comes.
func Open(path string) (*Dir, error) {
	if err := os.MkdirAll(path, dirMode); err != nil {
		return nil, fmt.Errorf("creating the state directory: %w", err)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, fmt.Errorf("opening the state directory: %w", err)
	}
	dir := &Dir{root: root}
	if err := errors.Join(dir.Write(probeName, nil), dir.Remove(probeName)); err != nil {
		return nil, errors.Join(fmt.Errorf("writing to the state directory: %w", err), root.Close())
	}
	return dir, nil
}

func (d *Dir) FS() fs.FS { return d.root.FS() }

// Write replaces the file in one step: whenever the process is killed, the name
// holds either the old content or all of the new.
func (d *Dir) Write(name string, data []byte) error {
	part := name + partSuffix
	if err := d.writePart(part, data); err != nil {
		return errors.Join(err, d.Remove(part))
	}
	return d.root.Rename(part, name)
}

func (d *Dir) writePart(part string, data []byte) error {
	file, err := d.root.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, fileMode)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	return errors.Join(err, file.Close())
}

// Remove deletes the file; one that is not there is no error.
func (d *Dir) Remove(name string) error {
	if err := d.root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (d *Dir) Close() error { return d.root.Close() }
