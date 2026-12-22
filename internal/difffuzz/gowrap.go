package difffuzz

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
)

// The harness is a package of its own and can neither name nor call what
// the compared package keeps to itself. So each side gets one more file, in
// the throwaway copy only, with a wrapper per compared function: it takes
// values testing.F generates, builds the arguments from them, calls the
// function and returns its results.

const (
	wrapFile = "janetcode_difffuzz_wrap.go"
	wrapCall = "JanetcodeDiffFuzz_"
	wrapShow = "JanetcodeDiffFuzzInput_"
	// goMaxParams bounds the generated values of one call: past it the
	// fuzzer's mutations rarely hit the one that matters. A struct's fields
	// past it keep their zero value.
	goMaxParams = 12
	// goMaxNesting bounds structs within structs.
	goMaxNesting = 2
)

// argBuilder turns parameter types into expressions over generated values.
type argBuilder struct {
	types  map[string]ast.Expr // the package's own types
	params []string            // the generated values' types, a0, a1, ...
	used   map[string]bool     // own types whose definition the arguments rely on
}

// take adds one generated value and returns its name.
func (b *argBuilder) take(ty string) string {
	b.params = append(b.params, ty)
	return fmt.Sprintf("a%d", len(b.params)-1)
}

// build is an expression of type ty made from generated values, or "".
func (b *argBuilder) build(ty ast.Expr, depth int) string {
	switch t := ty.(type) {
	case *ast.Ident:
		under, own := b.types[t.Name]
		if !own {
			if fuzzable[t.Name] {
				return b.take(t.Name)
			}
			return ""
		}
		b.used[t.Name] = true
		if st, ok := under.(*ast.StructType); ok {
			return b.structOf(t.Name, st, depth)
		}
		if depth >= goMaxNesting {
			return ""
		}
		if v := b.build(under, depth+1); v != "" {
			return t.Name + "(" + v + ")"
		}
	case *ast.StarExpr:
		id, ok := t.X.(*ast.Ident)
		if !ok {
			return ""
		}
		if st, ok := b.types[id.Name].(*ast.StructType); ok {
			b.used[id.Name] = true
			if v := b.structOf(id.Name, st, depth); v != "" {
				return "&" + v
			}
		}
	case *ast.ArrayType:
		switch typeText(t) {
		case "[]byte":
			// A function may write to its input: each call gets its own.
			return "append([]byte(nil), " + b.take("[]byte") + "...)"
		case "[]string":
			return "jcdfLines(" + b.take("string") + ")"
		}
	case *ast.SelectorExpr:
		switch typeText(t) {
		case "context.Context":
			return "jcdfcontext.Background()"
		case "time.Duration":
			return "jcdftime.Duration(" + b.take("int64") + ")"
		}
	}
	return ""
}

// structOf is a literal of the struct with the fields that can be
// generated; the others keep their zero value. None that can is "".
func (b *argBuilder) structOf(name string, st *ast.StructType, depth int) string {
	if depth >= goMaxNesting {
		return ""
	}
	var fields []string
	for _, f := range st.Fields.List {
		for _, n := range f.Names {
			if n.Name == "_" || len(b.params) >= goMaxParams {
				continue
			}
			before := len(b.params)
			if v := b.build(f.Type, depth+1); v != "" && len(b.params) > before {
				fields = append(fields, n.Name+": "+v)
			}
		}
	}
	if len(fields) == 0 {
		return ""
	}
	return name + "{" + strings.Join(fields, ", ") + "}"
}

// targetOf describes how to call fn, or says why it cannot be compared.
func targetOf(key string, fn *ast.FuncDecl, d goDecls, why string) (goTarget, string) {
	t := goTarget{name: fn.Name.Name, key: key, id: strings.ReplaceAll(key, ".", "_"), why: why}
	b := &argBuilder{types: d.types, used: map[string]bool{}}
	callee := fn.Name.Name
	if fn.Recv != nil {
		recv := b.build(fn.Recv.List[0].Type, 0)
		if recv == "" {
			return t, "on a type the fuzzer cannot build"
		}
		t.recv = recv
		callee = "(" + recv + ")." + fn.Name.Name
	}
	for _, f := range fn.Type.Params.List {
		ty, spread := f.Type, ""
		if e, ok := ty.(*ast.Ellipsis); ok {
			ty, spread = &ast.ArrayType{Elt: e.Elt}, "..."
		}
		for range max(len(f.Names), 1) {
			v := b.build(ty, 0)
			if v == "" {
				return t, "with parameters the fuzzer cannot generate"
			}
			t.args = append(t.args, v)
			t.spread = spread
		}
	}
	if len(b.params) == 0 {
		return t, "without parameters"
	}
	if len(b.params) > goMaxParams {
		return t, "with too many parameters"
	}
	if fn.Type.Results == nil || len(fn.Type.Results.List) == 0 {
		return t, "without results"
	}
	for _, f := range fn.Type.Results.List {
		if !showable(f.Type, d.types, map[string]bool{}, true) {
			return t, "with results that do not compare by value"
		}
		t.results += max(len(f.Names), 1)
	}
	t.params, t.call = b.params, callee+"("+strings.Join(t.args, ", ")+t.spread+")"
	for n := range b.used {
		t.types = append(t.types, n)
	}
	return t, ""
}

// showable reports whether a result type compares by value when printed: a
// basic type, an error (compared by its message), or a slice, array, map,
// pointer or struct of the package made of those. A function, a channel or
// an interface is not: what it holds cannot be told from the outside.
func showable(e ast.Expr, own map[string]ast.Expr, seen map[string]bool, top bool) bool {
	switch t := e.(type) {
	case *ast.Ident:
		if under, ok := own[t.Name]; ok {
			if seen[t.Name] {
				return true
			}
			seen[t.Name] = true
			return showable(under, own, seen, false)
		}
		return fuzzable[t.Name] || t.Name == "error" && top
	case *ast.ArrayType:
		return showable(t.Elt, own, seen, false)
	case *ast.MapType:
		return showable(t.Key, own, seen, false) && showable(t.Value, own, seen, false)
	case *ast.StarExpr:
		return showable(t.X, own, seen, false)
	case *ast.SelectorExpr:
		return typeText(t) == "time.Duration" || typeText(t) == "time.Time"
	case *ast.StructType:
		for _, f := range t.Fields.List {
			if !showable(f.Type, own, seen, false) {
				return false
			}
		}
		return true
	}
	return false
}

// writeWrappers adds the wrapper file to the package in dir.
func writeWrappers(dir, pkgName string, targets []goTarget) error {
	var b bytes.Buffer
	for _, t := range targets {
		var params, rs, verbs []string
		for i, ty := range t.params {
			params = append(params, fmt.Sprintf("a%d %s", i, ty))
		}
		for i := range t.results {
			rs = append(rs, fmt.Sprintf("r%d", i))
		}
		for range t.args {
			verbs = append(verbs, "%#v")
		}
		sig := "(" + strings.Join(params, ", ") + ")"
		fmt.Fprintf(&b, "func %s%s%s []any {\n\t%s := %s\n\treturn []any{%s}\n}\n\n", wrapCall, t.id, sig,
			strings.Join(rs, ", "), t.call, strings.Join(rs, ", "))
		format, vals := t.name+"("+strings.Join(verbs, ", ")+")", t.args
		if t.recv != "" {
			format, vals = "(%#v)."+format, append([]string{t.recv}, t.args...)
		}
		fmt.Fprintf(&b, "func %s%s%s string {\n\treturn jcdffmt.Sprintf(%q, %s)\n}\n\n", wrapShow, t.id, sig, format, strings.Join(vals, ", "))
	}
	b.WriteString("// jcdfLines is a list of strings from one generated string.\nfunc jcdfLines(s string) []string {\n\tif s == \"\" {\n\t\treturn nil\n\t}\n\treturn jcdfstrings.Split(s, \"\\n\")\n}\n")
	src := b.String()
	var head strings.Builder
	head.WriteString("// Code generated by janetcode difffuzz. DO NOT EDIT.\n\npackage " + pkgName + "\n\nimport (\n")
	for _, imp := range []string{"context", "fmt", "strings", "time"} {
		if strings.Contains(src, "jcdf"+imp+".") {
			head.WriteString("\tjcdf" + imp + " \"" + imp + "\"\n")
		}
	}
	head.WriteString(")\n\n")
	return os.WriteFile(filepath.Join(dir, wrapFile), []byte(head.String()+src), 0o644)
}

// renameMain gives a main package's copy a name that can be imported. Its
// tests go: they would still be in package main, and are not run here.
func renameMain(dir, name string) error {
	for file := range testSources(dir) {
		if err := os.Remove(filepath.Join(dir, file)); err != nil {
			return err
		}
	}
	src, err := goSources(dir)
	if err != nil {
		return err
	}
	for file, data := range src {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, file, data, parser.PackageClauseOnly)
		if err != nil {
			return err
		}
		if f.Name.Name != "main" {
			continue
		}
		at := fset.Position(f.Name.Pos()).Offset
		out := string(data[:at]) + name + string(data[at+len("main"):])
		if err := os.WriteFile(filepath.Join(dir, file), []byte(out), 0o644); err != nil {
			return err
		}
	}
	return nil
}
