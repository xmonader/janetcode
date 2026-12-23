package difffuzz

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// A fuzzed function is called for real, thousands of times, with inputs
// nobody chose: one that takes a path and deletes it must not be called at
// all. So before a function is fuzzed, everything its code can reach is
// followed, through the package and the module's other packages, and it is
// left out when any of that uses something outside a list of packages that
// only compute. The walk goes by name, not by type: it may refuse a
// function that is harmless, and what it cannot place it refuses. It is a
// filter, not the containment: source has routes it does not follow, and
// the sandbox (gosandbox.go) is what keeps those harmless.
//
// A package's init functions are not followed. They run on every import,
// with no fuzzed input, exactly as under the project's own tests.

// computes are the standard library's packages (and, with a trailing
// slash, trees) that touch nothing outside the process.
var computes = []string{
	"bufio", "bytes", "cmp", "compress/", "container/", "context", "crypto/", "embed", "encoding", "encoding/",
	"errors", "fmt", "go/ast", "go/constant", "go/doc", "go/format", "go/printer", "go/scanner", "go/token",
	"hash", "hash/", "html", "html/", "image", "image/", "index/suffixarray", "io", "io/fs", "iter", "maps",
	"math", "math/", "mime", "mime/", "net/mail", "net/netip", "net/textproto", "net/url", "path", "reflect",
	"regexp", "regexp/", "runtime", "slices", "sort", "strconv", "strings", "sync", "sync/atomic", "text/",
	"unicode", "unicode/", "unique",
	"golang.org/x/text/",
}

// partly are the packages of which only the named parts compute.
var partly = map[string]map[string]bool{
	"os": names("ErrNotExist ErrExist ErrPermission ErrInvalid ErrClosed ErrDeadlineExceeded IsNotExist IsExist IsPermission IsTimeout " +
		"PathSeparator PathListSeparator DevNull FileMode FileInfo DirEntry PathError LinkError SyscallError " +
		"ModePerm ModeDir ModeSymlink ModeNamedPipe ModeSocket ModeDevice ModeCharDevice ModeIrregular ModeSetuid ModeSetgid ModeSticky ModeType ModeAppend ModeExclusive ModeTemporary " +
		"O_RDONLY O_WRONLY O_RDWR O_APPEND O_CREATE O_EXCL O_SYNC O_TRUNC Getenv LookupEnv Expand IsPathSeparator " +
		"UserHomeDir UserConfigDir UserCacheDir TempDir Getpid Getuid Getgid Getwd Hostname Executable Args"),
	"path/filepath": names("Base Clean Dir Ext FromSlash ToSlash IsAbs IsLocal Join Match Rel Split SplitList VolumeName Separator ListSeparator ErrBadPattern SkipDir SkipAll WalkFunc"),
	"go/parser":     names("ParseExpr Mode AllErrors ParseComments SkipObjectResolution ImportsOnly PackageClauseOnly DeclarationErrors Trace"),
	"net":           names("ParseIP ParseCIDR ParseMAC SplitHostPort JoinHostPort IP IPNet IPMask IPv4 CIDRMask IPv4len IPv6len HardwareAddr"),
	"net/http":      names("StatusText Header CanonicalHeaderKey DetectContentType ParseTime TimeFormat MethodGet MethodPost MethodPut MethodDelete MethodPatch MethodHead MethodOptions"),
	"time": names("Duration Time Month Weekday Location ParseDuration Parse ParseInLocation Date Unix UnixMilli UnixMicro UTC Local Now Since Until " +
		"Nanosecond Microsecond Millisecond Second Minute Hour January February March April May June July August September October November December " +
		"Sunday Monday Tuesday Wednesday Thursday Friday Saturday Layout ANSIC UnixDate RubyDate RFC822 RFC822Z RFC850 RFC1123 RFC1123Z RFC3339 RFC3339Nano Kitchen Stamp StampMilli StampMicro StampNano DateTime DateOnly TimeOnly"),
}

func names(list string) map[string]bool {
	m := map[string]bool{}
	for _, n := range strings.Fields(list) {
		m[n] = true
	}
	return m
}

// onlyComputes reports whether using name from the package at imp is
// harmless; name "" asks about the package as a whole.
func onlyComputes(imp, name string) bool {
	if p, ok := partly[imp]; ok {
		return p[name]
	}
	if imp == "crypto/tls" || imp == "mime/multipart" { // connects; spills to temporary files
		return false
	}
	for _, c := range computes {
		if imp == c || strings.HasSuffix(c, "/") && strings.HasPrefix(imp, c) {
			return true
		}
	}
	return false
}

// pureDecl is one declaration and what the names in its file mean.
type pureDecl struct {
	node ast.Node
	file *pureFile
}

type pureFile struct {
	imports map[string]string // the name a file uses for each import
	dots    []string          // imports whose names are used bare
}

type purePkg struct {
	decls   map[string][]pureDecl // functions, variables, constants and types
	methods map[string][]pureDecl // methods, whatever their type
	err     bool                  // it could not be read or parsed
}

// purity answers what a module's functions can reach.
type purity struct {
	root, modPath string
	pkgs          map[string]*purePkg
}

func newPurity(root, modPath string) *purity {
	return &purity{root: root, modPath: modPath, pkgs: map[string]*purePkg{}}
}

func (p *purity) inModule(imp string) bool {
	return imp == p.modPath || strings.HasPrefix(imp, p.modPath+"/")
}

func (p *purity) load(imp string) *purePkg {
	if k, ok := p.pkgs[imp]; ok {
		return k
	}
	k := &purePkg{decls: map[string][]pureDecl{}, methods: map[string][]pureDecl{}}
	p.pkgs[imp] = k
	src, err := goSources(filepath.Join(p.root, filepath.FromSlash(strings.TrimPrefix(strings.TrimPrefix(imp, p.modPath), "/"))))
	if err != nil || len(src) == 0 {
		k.err = true
		return k
	}
	for name, data := range src {
		// Names are resolved within the file, so that a local variable is
		// told from an import whose name is not its path's last element.
		f, err := parser.ParseFile(token.NewFileSet(), name, data, 0)
		if err != nil {
			k.err = true
			return k
		}
		pf := &pureFile{imports: map[string]string{}}
		for _, s := range f.Imports {
			ip, err := strconv.Unquote(s.Path.Value)
			if err != nil {
				continue
			}
			switch {
			case s.Name == nil:
				pf.imports[p.packageName(ip)] = ip
			case s.Name.Name == ".":
				pf.dots = append(pf.dots, ip)
			default:
				pf.imports[s.Name.Name] = ip
			}
		}
		for _, d := range f.Decls {
			switch x := d.(type) {
			case *ast.FuncDecl:
				if x.Recv != nil {
					k.methods[x.Name.Name] = append(k.methods[x.Name.Name], pureDecl{x, pf})
				} else if x.Name.Name != "init" {
					k.decls[x.Name.Name] = append(k.decls[x.Name.Name], pureDecl{x, pf})
				}
			case *ast.GenDecl:
				for _, s := range x.Specs {
					switch v := s.(type) {
					case *ast.ValueSpec:
						for _, n := range v.Names {
							k.decls[n.Name] = append(k.decls[n.Name], pureDecl{v, pf})
						}
					case *ast.TypeSpec:
						k.decls[v.Name.Name] = append(k.decls[v.Name.Name], pureDecl{v, pf})
					}
				}
			}
		}
	}
	return k
}

// packageName is what a file calls an unnamed import: for one of the
// module's packages what its clause says, otherwise the path's last
// element. A wrong guess is refused where it is used (see scan).
func (p *purity) packageName(imp string) string {
	if p.inModule(imp) {
		dir := filepath.Join(p.root, filepath.FromSlash(strings.TrimPrefix(strings.TrimPrefix(imp, p.modPath), "/")))
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if !goSource(e.Name()) {
				continue
			}
			if f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, e.Name()), nil, parser.PackageClauseOnly); err == nil {
				return f.Name.Name
			}
		}
	}
	base := path.Base(imp)
	if len(base) > 1 && base[0] == 'v' && strings.Trim(base[1:], "0123456789") == "" {
		base = path.Base(path.Dir(imp))
	}
	return base
}

// walk is one function's reach.
type walk struct {
	p        *purity
	done     map[ast.Node]bool
	queue    []func()
	pkgs     map[string]bool // module packages something was reached in
	selected map[string]bool // names used as methods or fields
	why      string
}

// reaches names what the function fn (a method's plain name) of the
// package at imp can reach that does not only compute, or "".
func (p *purity) reaches(imp, fn string) string {
	w := &walk{p: p, done: map[ast.Node]bool{}, pkgs: map[string]bool{}, selected: map[string]bool{}}
	k := p.load(imp)
	if k.err {
		return "code that could not be read"
	}
	w.enter(imp)
	// The methods fmt and errors call without being asked by name.
	for _, m := range []string{"String", "Error", "GoString", "Format"} {
		w.selectName(m)
	}
	w.name(imp, fn)
	w.selectName(fn)
	for len(w.queue) > 0 && w.why == "" {
		next := w.queue[0]
		w.queue = w.queue[1:]
		next()
	}
	return w.why
}

func (w *walk) refuse(what string) {
	if w.why == "" {
		w.why = what
	}
}

func (w *walk) enter(imp string) {
	if w.pkgs[imp] {
		return
	}
	w.pkgs[imp] = true
	sel := make([]string, 0, len(w.selected))
	for n := range w.selected {
		sel = append(sel, n)
	}
	sort.Strings(sel)
	for _, n := range sel {
		w.methods(imp, n)
	}
}

func (w *walk) methods(imp, name string) {
	for _, d := range w.p.load(imp).methods[name] {
		w.add(imp, d)
	}
}

// selectName is x.name for a value x: any method of that name, in any
// package something was reached in, may be the one called.
func (w *walk) selectName(name string) {
	if w.selected[name] {
		return
	}
	w.selected[name] = true
	for imp := range w.pkgs {
		w.methods(imp, name)
	}
}

func (w *walk) name(imp, name string) bool {
	ds := w.p.load(imp).decls[name]
	for _, d := range ds {
		w.add(imp, d)
	}
	return len(ds) > 0
}

func (w *walk) add(imp string, d pureDecl) {
	if !w.done[d.node] {
		w.done[d.node] = true
		w.queue = append(w.queue, func() { w.scan(imp, d) })
	}
}

// use is name used from the package at imp.
func (w *walk) use(imp, name string) {
	if !w.p.inModule(imp) {
		if !onlyComputes(imp, name) {
			w.refuse(imp + "." + name)
		}
		return
	}
	if w.p.load(imp).err {
		w.refuse(imp + ", which could not be read")
		return
	}
	w.enter(imp)
	w.name(imp, name)
}

func (w *walk) scan(imp string, d pureDecl) {
	if fn, ok := d.node.(*ast.FuncDecl); ok && fn.Body == nil {
		w.refuse(fn.Name.Name + ", which is not written in Go")
		return
	}
	if v, ok := d.node.(*ast.ValueSpec); ok && len(v.Values) == 0 && w.settable(imp, v.Type) {
		w.refuse(v.Names[0].Name + ", a hook set elsewhere")
		return
	}
	for _, dot := range d.file.dots {
		if w.p.inModule(dot) || partly[dot] != nil || !onlyComputes(dot, "") {
			w.refuse(dot + ", imported without a name")
			return
		}
	}
	ast.Inspect(d.node, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.SelectorExpr:
			id, ok := x.X.(*ast.Ident)
			if !ok {
				w.selectName(x.Sel.Name)
				ast.Inspect(x.X, func(m ast.Node) bool { return w.visit(imp, d, m) })
				return false
			}
			// A local variable may carry an import's name.
			if ip, ok := d.file.imports[id.Name]; ok && id.Obj == nil {
				w.use(ip, x.Sel.Name)
				return false
			}
			w.selectName(x.Sel.Name)
			if !w.name(imp, id.Name) && id.Obj == nil {
				// Neither declared here nor an import by a name known.
				w.refuse(id.Name + "." + x.Sel.Name + ", from a package that could not be placed")
			}
			return false
		}
		return w.visit(imp, d, n)
	})
}

// visit handles a node below a selector or outside one.
func (w *walk) visit(imp string, d pureDecl, n ast.Node) bool {
	switch x := n.(type) {
	case *ast.SelectorExpr:
		w.scanExpr(imp, d, x)
		return false
	case *ast.Ident:
		w.name(imp, x.Name)
	}
	return true
}

func (w *walk) scanExpr(imp string, d pureDecl, x *ast.SelectorExpr) {
	if !w.done[x] {
		w.done[x] = true
		w.scan(imp, pureDecl{x, d.file})
	}
}

// settable reports whether a variable of type t, declared without a
// value, is given its behaviour somewhere the walk does not look.
func (w *walk) settable(imp string, t ast.Expr) bool {
	switch x := t.(type) {
	case *ast.FuncType, *ast.InterfaceType:
		return true
	case *ast.Ident:
		for _, d := range w.p.load(imp).decls[x.Name] {
			if s, ok := d.node.(*ast.TypeSpec); ok {
				if _, own := s.Type.(*ast.Ident); !own && w.settable(imp, s.Type) {
					return true
				}
			}
		}
	}
	return false
}
