// Command mutate breaks one Go file in many small ways, one at a time, and runs
// its tests against each: a change no test notices is something no test checks.
// Not every survivor matters. Some change nothing anyone could see, so read
// them rather than count them.
//
//	go run ./internal/tools/mutate [-tests ./pkg,./other] path/to/file.go
//
// The file on disk is never written; each change goes to `go test` as an overlay.
package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

func main() {
	log.SetFlags(0)
	tests := flag.String("tests", "", "comma-separated packages to test, in order (default: the file's own)")
	workers := flag.Int("j", max(1, runtime.NumCPU()/2), "how many changes to test at once")
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, flag.Arg(0), *tests, *workers); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, path, tests string, workers int) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	src, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	changes, err := changesTo(src)
	if err != nil {
		return err
	}
	packages := strings.Split(cmp.Or(tests, filepath.Dir(path)), ",")

	// Tests that fail as things are would make every change look noticed.
	if noticed, output, err := testsNotice(ctx, path, src, packages); err != nil {
		return err
	} else if noticed {
		return fmt.Errorf("the tests fail before anything is changed:\n%s", output)
	}

	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	shown, err := filepath.Rel(dir, path)
	if err != nil {
		return err
	}

	var unnoticed, tried atomic.Int64
	var group sync.WaitGroup
	turns := make(chan struct{}, workers)
	for _, c := range changes {
		turns <- struct{}{}
		group.Go(func() {
			defer func() { <-turns }()
			noticed, output, err := testsNotice(ctx, path, c.applyTo(src), packages)
			if err != nil || strings.Contains(output, "[build failed]") {
				return
			}
			tried.Add(1)
			if !noticed {
				unnoticed.Add(1)
				fmt.Printf("%s:%d: %s: %s\n", shown, c.line, c.what, c.source(src))
			}
		})
	}
	group.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	fmt.Printf("%d of %d changes went unnoticed\n", unnoticed.Load(), tried.Load())
	return nil
}

// testsNotice reports whether any package's tests fail with src as the file at
// path. Tests that hang, as a changed loop can make them, count as failing. Those
// that -short leaves out are too slow to repeat for every change.
func testsNotice(ctx context.Context, path string, src []byte, packages []string) (noticed bool, output string, err error) {
	dir, err := os.MkdirTemp("", "mutate")
	if err != nil {
		return false, "", err
	}
	defer os.RemoveAll(dir)

	changed := filepath.Join(dir, "changed.go")
	if err := os.WriteFile(changed, src, 0o600); err != nil {
		return false, "", err
	}
	raw, err := json.Marshal(map[string]map[string]string{"Replace": {path: changed}})
	if err != nil {
		return false, "", err
	}
	overlay := filepath.Join(dir, "overlay.json")
	if err := os.WriteFile(overlay, raw, 0o600); err != nil {
		return false, "", err
	}

	for _, pkg := range packages {
		out, err := exec.CommandContext(ctx, "go", "test", "-short", "-overlay", overlay, "-failfast", "-vet=off", "-timeout=60s", pkg).CombinedOutput()
		var failed *exec.ExitError
		switch {
		case errors.As(err, &failed):
			return true, string(out), nil
		case err != nil:
			return false, "", err
		}
	}
	return false, "", nil
}

// change replaces src[from:to] with other text.
type change struct {
	from, to int
	with     string
	line     int
	what     string
}

func (c change) applyTo(src []byte) []byte {
	return slices.Concat(src[:c.from], []byte(c.with), src[c.to:])
}

// source is the line the change is on, as it stands.
func (c change) source(src []byte) string {
	return string(bytes.TrimSpace(bytes.Split(src, []byte("\n"))[c.line-1]))
}

var swaps = map[token.Token][]token.Token{
	token.ADD: {token.SUB}, token.SUB: {token.ADD}, token.MUL: {token.QUO}, token.QUO: {token.MUL}, token.REM: {token.MUL},
	token.LSS: {token.LEQ, token.GEQ}, token.LEQ: {token.LSS, token.GTR},
	token.GTR: {token.GEQ, token.LEQ}, token.GEQ: {token.GTR, token.LSS},
	token.EQL: {token.NEQ}, token.NEQ: {token.EQL}, token.LAND: {token.LOR}, token.LOR: {token.LAND},
	token.ADD_ASSIGN: {token.SUB_ASSIGN}, token.SUB_ASSIGN: {token.ADD_ASSIGN},
	token.CONTINUE: {token.BREAK},
}

func changesTo(src []byte) ([]change, error) {
	files := token.NewFileSet()
	file, err := parser.ParseFile(files, "", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}

	var changes []change
	add := func(from, to token.Pos, with, what string) {
		at := files.Position(from)
		changes = append(changes, change{from: at.Offset, to: files.Position(to).Offset, with: with, line: at.Line, what: what})
	}
	swap := func(at token.Pos, op token.Token) {
		for _, other := range swaps[op] {
			add(at, at+token.Pos(len(op.String())), other.String(), fmt.Sprintf("%s made %s", op, other))
		}
	}

	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.ImportSpec:
			return false
		case *ast.CallExpr:
			// What is logged is not worth a test.
			if name := calledName(n); strings.HasPrefix(name, "slog.") {
				return false
			}
		case *ast.BinaryExpr:
			swap(n.OpPos, n.Op)
		case *ast.AssignStmt:
			swap(n.TokPos, n.Tok)
			if _, plain := n.Lhs[0].(*ast.Ident); n.Tok == token.ASSIGN && len(n.Lhs) == 1 && !plain {
				add(n.Lhs[0].Pos(), n.Lhs[0].End(), "_", "assignment dropped")
			}
		case *ast.UnaryExpr:
			if n.Op == token.NOT || n.Op == token.SUB {
				add(n.OpPos, n.OpPos+1, "", n.Op.String()+" dropped")
			}
		case *ast.BranchStmt:
			if n.Label == nil {
				swap(n.TokPos, n.Tok)
			}
		case *ast.ExprStmt:
			if call, ok := n.X.(*ast.CallExpr); ok && !strings.HasPrefix(calledName(call), "slog.") && !strings.HasSuffix(calledName(call), "ock") {
				add(n.Pos(), n.End(), "", "call dropped")
			}
		case *ast.BasicLit:
			if number, err := strconv.ParseInt(n.Value, 0, 64); n.Kind == token.INT && err == nil {
				add(n.Pos(), n.End(), strconv.FormatInt(number+1, 10), fmt.Sprintf("%s made %d", n.Value, number+1))
			}
		case *ast.Ident:
			if n.Name == "true" || n.Name == "false" {
				other := strconv.FormatBool(n.Name == "false")
				add(n.Pos(), n.End(), other, n.Name+" made "+other)
			}
		}
		return true
	})
	return changes, nil
}

// calledName is the call's function as pkg.Name or value.Method, or empty for
// anything longer.
func calledName(call *ast.CallExpr) string {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	if on, ok := selector.X.(*ast.Ident); ok {
		return on.Name + "." + selector.Sel.Name
	}
	return "." + selector.Sel.Name
}
