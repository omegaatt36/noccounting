package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpenState(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name  string
		path  string
		keeps bool
	}{
		{name: "not set", path: ""},
		{name: "cannot be used", path: file},
		{name: "a directory to come", path: filepath.Join(t.TempDir(), "state"), keeps: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := openState(t.Context(), tt.path); (got != nil) != tt.keeps {
				t.Errorf("openState() = %v, want it to keep receipts: %v", got, tt.keeps)
			}
		})
	}
}
