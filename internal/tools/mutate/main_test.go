package main

import (
	"slices"
	"testing"
)

func TestChangesTo_EachIsTheFileWithOneThingBroken(t *testing.T) {
	const before = "package p\n\nfunc f(a, b int) bool { slog.Info(\"x\", 1); return !(a < 2) }\n"

	changes, err := changesTo([]byte(before))
	if err != nil {
		t.Fatalf("changesTo() error = %v", err)
	}

	var got []string
	for _, c := range changes {
		got = append(got, string(c.applyTo([]byte(before)))[len("package p\n\nfunc f(a, b int) bool { slog.Info(\"x\", 1); "):])
	}
	want := []string{
		"return (a < 2) }\n",
		"return !(a <= 2) }\n",
		"return !(a >= 2) }\n",
		"return !(a < 3) }\n",
	}
	if !slices.Equal(got, want) {
		t.Errorf("changesTo() = %q, want %q", got, want)
	}
	if changes[0].line != 3 {
		t.Errorf("line = %d, want 3", changes[0].line)
	}
}
