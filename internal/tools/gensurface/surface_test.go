package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"strings"
	"testing"
)

// TestParsePackageRejectsHostDependentSources pins the golden's host
// independence: a frozen package that grows OS/build-tagged or cgo files
// must fail the extraction loudly instead of silently producing different
// surfaces on different CI runners.
func TestParsePackageRejectsHostDependentSources(t *testing.T) {
	cases := []listedPkg{
		{ImportPath: "example.com/p", IgnoredGoFiles: []string{"x_windows.go"}},
		{ImportPath: "example.com/p", CgoFiles: []string{"cgo.go"}},
	}
	for _, pkg := range cases {
		if _, err := parsePackage(pkg); err == nil || !strings.Contains(err.Error(), "host-independent") {
			t.Fatalf("parsePackage(%+v) err = %v, want host-dependent rejection", pkg, err)
		}
	}
}

// TestUnexportedReceiverType covers generic receivers: exported methods on an
// unexported generic type are unreachable through the package's nameable API
// and must not enter the golden (pointer and instantiation layers both
// unwrap).
func TestUnexportedReceiverType(t *testing.T) {
	src := `package p

type hidden[T any] struct{}

func (hidden[T]) Method() {}
func (*hidden[T]) PtrMethod() {}
func (*hidden[int]) PtrIntMethod() {}

type Exported[T any] struct{}

func (Exported[T]) Method() {}
func (*Exported[T]) PtrMethod() {}
`
	f, err := parser.ParseFile(token.NewFileSet(), "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]bool)
	for _, decl := range f.Decls {
		fd, ok := decl.(*ast.FuncDecl)
		if !ok || fd.Recv == nil {
			continue
		}
		recv := fd.Recv.List[0].Type
		got[receiverText(t, recv)+"."+fd.Name.Name] = unexportedReceiverType(recv)
	}
	for key, wantUnexported := range map[string]bool{
		"hidden[T].Method":          true,
		"*hidden[T].PtrMethod":      true,
		"*hidden[int].PtrIntMethod": true,
		"Exported[T].Method":        false,
		"*Exported[T].PtrMethod":    false,
	} {
		gotVal, ok := got[key]
		if !ok {
			t.Fatalf("receiver %s not parsed (got %v)", key, got)
		}
		if gotVal != wantUnexported {
			t.Errorf("unexportedReceiverType(%s) = %v, want %v", key, gotVal, wantUnexported)
		}
	}
}

// receiverText renders a receiver expression for stable map keys.
func receiverText(t *testing.T, expr ast.Expr) string {
	t.Helper()
	var b bytes.Buffer
	if err := printer.Fprint(&b, token.NewFileSet(), expr); err != nil {
		t.Fatal(err)
	}
	return b.String()
}
