package bot

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
	"time"
)

// StateFiles is where receipts are kept for the next process. Write replaces a
// file in one step, and Remove of a file that is not there is no error.
type StateFiles interface {
	FS() fs.FS
	Write(name string, data []byte) error
	Remove(name string) error
}

const (
	recordSuffix = ".json"
	photoSuffix  = ".photo"
)

// recordVersion is raised when an older noccounting would misread a record.
const recordVersion = 1

var errOtherVersion = errors.New("written by another version of noccounting")

// keptFiles keeps one JSON record per id, and a photo beside it, under names
// that start with prefix. Without StateFiles it keeps nothing. A file that
// cannot be written is only logged: the receipt still works until a restart.
// Its owner's lock guards it.
type keptFiles struct {
	files  StateFiles
	prefix string
	// written is what each record's file holds, so that one that did not change
	// is not written again.
	written map[string]string
}

func (k *keptFiles) save(id string, record any) {
	if k.files == nil {
		return
	}
	data, err := json.Marshal(record)
	if err != nil {
		slog.Error("Failed to encode a receipt to keep it over a restart", "receipt_id", id, "error", err)
		return
	}
	if k.written[id] == string(data) {
		return
	}
	if err := k.files.Write(k.prefix+id+recordSuffix, data); err != nil {
		slog.Error("Failed to keep a receipt over a restart", "receipt_id", id, "error", err)
		// Its files are in use all the same, and the next change tries again.
		data = nil
	}
	k.written[id] = string(data)
}

func (k *keptFiles) remove(id string) {
	if k.files == nil {
		return
	}
	delete(k.written, id)
	// The record goes first: a photo alone is swept, a record alone would come
	// back as a receipt that lost its photo.
	for _, suffix := range []string{recordSuffix, photoSuffix} {
		if err := k.files.Remove(k.prefix + id + suffix); err != nil {
			slog.Error("Failed to remove a kept receipt", "receipt_id", id, "error", err)
		}
	}
}

// savePhoto reports whether the photo is in its file, and so need not stay in memory.
func (k *keptFiles) savePhoto(id string, photo []byte) bool {
	if k.files == nil {
		return false
	}
	if err := k.files.Write(k.prefix+id+photoSuffix, photo); err != nil {
		slog.Error("Failed to keep a receipt's photo over a restart", "receipt_id", id, "error", err)
		return false
	}
	return true
}

func (k *keptFiles) photo(id string) ([]byte, error) {
	if k.files == nil {
		return nil, fs.ErrNotExist
	}
	return fs.ReadFile(k.files.FS(), k.prefix+id+photoSuffix)
}

// load hands every record to restore. One that cannot be read is logged and left
// for sweep, so going back to the version that wrote it finds it again.
func (k *keptFiles) load(restore func(id string, data []byte) error) {
	k.written = make(map[string]string)
	entries, err := fs.ReadDir(k.files.FS(), ".")
	if err != nil {
		slog.Error("Failed to list the kept receipts", "error", err)
		return
	}
	for _, entry := range entries {
		id, ours := strings.CutPrefix(entry.Name(), k.prefix)
		id, record := strings.CutSuffix(id, recordSuffix)
		if !ours || !record {
			continue
		}
		data, err := fs.ReadFile(k.files.FS(), entry.Name())
		if err == nil {
			k.written[id] = string(data)
			err = restore(id, data)
		}
		if err != nil {
			delete(k.written, id)
			slog.Error("Failed to restore a kept receipt", "file", entry.Name(), "error", err)
		}
	}
}

// sweep removes files that belong to no record here and were last written before
// cutoff: half-written ones, and ones load could not read.
func (k *keptFiles) sweep(cutoff time.Time) {
	if k.files == nil {
		return
	}
	entries, err := fs.ReadDir(k.files.FS(), ".")
	if err != nil {
		slog.Error("Failed to list the kept receipts", "error", err)
		return
	}
	for _, entry := range entries {
		rest, ours := strings.CutPrefix(entry.Name(), k.prefix)
		id, _, _ := strings.Cut(rest, ".")
		if _, inUse := k.written[id]; !ours || inUse {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || !info.ModTime().Before(cutoff) {
			continue
		}
		if err := k.files.Remove(entry.Name()); err != nil {
			slog.Error("Failed to remove a leftover file", "file", entry.Name(), "error", err)
		}
	}
}

func decodeRecord[T any](data []byte) (T, error) {
	var head struct {
		Version int `json:"version"`
	}
	var record T
	if err := json.Unmarshal(data, &head); err != nil {
		return record, err
	}
	if head.Version != recordVersion {
		return record, fmt.Errorf("%w: format %d", errOtherVersion, head.Version)
	}
	err := json.Unmarshal(data, &record)
	return record, err
}
