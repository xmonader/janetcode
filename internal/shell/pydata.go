package shell

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// pythonData reports a line whose here-documents are all Python programs
// that cannot start a process, so that their text is data: a README or a
// C file being edited may say `poweroff` as often as it likes. The other
// commands on the line must be ones that run none of it, or a plain make.
//
// make is different, since it runs what the program may have written to a
// Makefile. recipes are then the lines of the program's strings that make
// would hand to a shell, to be judged as commands.
//
// Anything not recognised is not data, and the whole text is judged.
func pythonData(command string) (recipes []string, ok bool) {
	const mark = "\x04" // stands where a << operator stood
	if strings.Contains(command, mark) {
		return nil, false
	}
	stripped, docs, ok := cutHeredocs(command, " "+mark+" ")
	if !ok || functionDef.MatchString(stripped) || len(substitutions(stripped)) > 0 {
		return nil, false
	}
	fed, made := 0, false
	for _, seg := range Segments(stripped) {
		words := Words(seg)
		switch {
		case strings.Contains(seg, mark):
			if !readsPythonFromStdin(words, mark) || readsOtherInput(seg) {
				return nil, false
			}
			fed += strings.Count(seg, mark)
		case plainMake(words) && !hidesWords(seg):
			made = true
		case !leavesTextAlone(words, stripped, command):
			return nil, false
		case len(words) > 0 && slices.Contains(words, "git") && gitConfigFiles.MatchString(command):
			return nil, false // the program may have written the hook git runs
		}
	}
	if fed != len(docs) {
		return nil, false
	}
	for _, d := range docs {
		literals, inert := inertPython(d.body)
		if !d.quoted || !inert {
			return nil, false
		}
		if made {
			recipes = append(recipes, recipeLines(literals)...)
		}
	}
	return recipes, true
}

var redirectWord = regexp.MustCompile(`^(?:\d*|&)(?:>>|>\||>&|<&|>|<)(.*)$`)

// hidesWords reports a < or > that is quoted or escaped. It is a word the
// program receives, which withoutRedirects, seeing only the word, would
// take for a redirection and drop along with the word after it.
func hidesWords(seg string) bool {
	if strings.Contains(seg, "$'") {
		return true
	}
	kind := lexPiece(seg).kind
	for i := range seg {
		if (seg[i] == '<' || seg[i] == '>') && kind[i] != lexPlain {
			return true
		}
	}
	return false
}

// withoutRedirects drops the redirections from a command's words.
func withoutRedirects(words []string) []string {
	var out []string
	for i := 0; i < len(words); i++ {
		w := words[i]
		if m := redirectWord.FindStringSubmatch(w); m != nil {
			if m[1] == "" {
				i++ // the target is the next word
			}
			continue
		}
		if k := strings.IndexAny(w, "<>"); k >= 0 {
			if strings.TrimLeft(w[k:], "<>&|") == "" {
				i++
			}
			w = strings.TrimSuffix(w[:k], "&")
		}
		out = append(out, w)
	}
	return out
}

var wholeNumber = regexp.MustCompile(`^\d+$`)

// readsOtherInput reports a command whose here-document may not be where
// its program comes from: another input is redirected, or a number stands
// among the words, as in 3<<EOF.
func readsOtherInput(seg string) bool {
	return slices.ContainsFunc(redirections(seg), func(r redirection) bool { return strings.HasPrefix(r.op, "<") }) ||
		slices.ContainsFunc(Words(seg), wholeNumber.MatchString)
}

// readsPythonFromStdin reports `python3 -` or `python3` with no script.
func readsPythonFromStdin(words []string, mark string) bool {
	words = withoutRedirects(slices.DeleteFunc(words, func(w string) bool { return w == mark }))
	for len(words) > 0 && safeAssignments.MatchString(words[0]) && !strings.HasPrefix(words[0], "PYTHONPATH=") {
		words = words[1:]
	}
	if len(words) == 0 {
		return false
	}
	switch words[0] {
	case "python", "python3", "/usr/bin/python3", "/bin/python3":
		return len(words) == 1 || words[1] == "-"
	}
	return false
}

var (
	makeFlag   = regexp.MustCompile(`^(-j[0-9]*|-[skB]+|--no-print-directory)$`)
	makeTarget = regexp.MustCompile(`^\w[\w.-]*$`)
)

// plainMake reports a make that reads the directory's own Makefile and is
// given nothing that changes what runs it: no -f, -C or VAR=value.
func plainMake(words []string) bool {
	words = withoutRedirects(words)
	if len(words) == 0 || path.Base(words[0]) != words[0] || words[0] != "make" {
		return false
	}
	return !slices.ContainsFunc(words[1:], func(w string) bool { return !makeFlag.MatchString(w) && !makeTarget.MatchString(w) })
}

// inlineRecipe captures the command of a `target: ; command` rule.
var inlineRecipe = regexp.MustCompile(`^[^\s=:]+[^=:]*::?[^=;]*;(.*)$`)

var stringEscapes = strings.NewReplacer(`\\`, `\`, `\n`, "\n", `\t`, "\t")

// recipeLines are the lines of the strings that a Makefile would run.
func recipeLines(literals []string) []string {
	var out []string
	for _, lit := range literals {
		for _, line := range strings.Split(stringEscapes.Replace(lit), "\n") {
			if recipe, ok := strings.CutPrefix(line, "\t"); ok {
				out = append(out, strings.TrimLeft(recipe, "@+- \t"))
			} else if m := inlineRecipe.FindStringSubmatch(line); m != nil {
				out = append(out, strings.TrimLeft(m[1], "@+- \t"))
			}
		}
	}
	return out
}

// inertModules are the imports a program may make and still be inert: none
// starts a process or evaluates text under a name pyLaunches misses.
var inertModules = map[string]bool{
	"base64": true, "collections": true, "csv": true, "datetime": true, "difflib": true, "fnmatch": true,
	"functools": true, "glob": true, "hashlib": true, "io": true, "itertools": true, "json": true,
	"math": true, "os": true, "pathlib": true, "re": true, "shutil": true, "struct": true, "sys": true,
	"tempfile": true, "textwrap": true, "time": true,
}

// pyLaunches matches the names through which a program starts a process,
// evaluates text, or reaches a name it does not spell out.
var pyLaunches = regexp.MustCompile(`system|popen|Popen|exec|spawn|fork|startfile|subprocess|import_module|load_module|check_output|check_call|` +
	`^(eval|pty|help|breakpoint|getattr|setattr|globals|locals|vars|modules|builtins|_getframe|[fg]_(globals|builtins|locals)|(gi|tb|cr|ag)_frame|get_field|Formatter|meta_path|path_hooks|path_importer_cache|singledispatch|singledispatchmethod)$`)

var pyName = regexp.MustCompile(`[A-Za-z_]\w*`)

// inertPython reports that a Python program cannot start a process, and
// returns the contents of its string literals. It reads only enough Python
// to tell code from strings and comments, and says no to whatever would
// make that uncertain.
func inertPython(src string) (literals []string, ok bool) {
	// Python ends a line at a bare \r, and a coding comment can change
	// what every byte after it means.
	if strings.ContainsAny(src, "\r\x00") || codingComment.MatchString(src) {
		return nil, false
	}
	code, literals, ok := splitPython(src)
	if !ok {
		return nil, false
	}
	// Python folds other letters onto ASCII ones in names.
	for i := 0; i < len(code); i++ {
		if code[i] >= 0x80 {
			return nil, false
		}
	}
	for _, at := range pyName.FindAllStringIndex(code, -1) {
		name := code[at[0]:at[1]]
		attribute := at[0] > 0 && code[at[0]-1] == '.'
		switch {
		case pyLaunches.MatchString(name),
			name == "compile" && !attribute,
			attribute && strings.HasPrefix(name, "_"),
			strings.HasPrefix(name, "__") && name != "__name__" && name != "__file__":
			return nil, false
		}
	}
	return literals, importsOnly(code, inertModules)
}

var codingComment = regexp.MustCompile(`\A(?:[^\n]*\n)?[ \t\f]*#[^\n]*coding[:=]`)

var (
	pyFromImport = regexp.MustCompile(`^\s*from\s+([\w.]+)\s+import\b[^;]*$`)
	pyImport     = regexp.MustCompile(`^\s*import\s+([\w. \t,]+)$`)
	pyImportWord = regexp.MustCompile(`\bimport\b`)
)

// importsOnly reports that every import is a plain statement naming
// allowed modules. An import written any other way is refused.
func importsOnly(code string, allowed map[string]bool) bool {
	for _, stmt := range strings.FieldsFunc(code, func(r rune) bool { return r == '\n' || r == ';' }) {
		if !pyImportWord.MatchString(stmt) {
			continue
		}
		var modules []string
		if m := pyFromImport.FindStringSubmatch(stmt); m != nil && !strings.Contains(stmt, "*") {
			modules = []string{m[1]}
		} else if m := pyImport.FindStringSubmatch(stmt); m != nil {
			for _, part := range strings.Split(m[1], ",") {
				if f := strings.Fields(part); len(f) > 0 {
					modules = append(modules, f[0])
				}
			}
		}
		if len(modules) == 0 {
			return false
		}
		for _, m := range modules {
			top, _, _ := strings.Cut(m, ".")
			if !allowed[top] {
				return false
			}
		}
	}
	return true
}

// splitPython separates a program into its code, with each string and
// comment blanked, and the contents of its strings. ok is false for a
// string that never ends and for an f-string whose fields hold quotes,
// which newer Pythons read differently from older ones.
func splitPython(src string) (code string, literals []string, ok bool) {
	var b strings.Builder
	for i := 0; i < len(src); {
		switch c := src[i]; c {
		case '#':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case '\'', '"':
			quote := src[i : i+1]
			if triple := strings.Repeat(quote, 3); strings.HasPrefix(src[i:], triple) {
				quote = triple
			}
			j := i + len(quote)
			for ; j < len(src) && !strings.HasPrefix(src[j:], quote); j++ {
				if src[j] == '\\' {
					j++
				} else if src[j] == '\n' && len(quote) == 1 {
					return "", nil, false
				}
			}
			if j >= len(src) {
				return "", nil, false
			}
			lit := src[i+len(quote) : j]
			literals = append(literals, lit)
			if isFString(src[:i]) {
				fields, ok := fStringFields(lit)
				if !ok {
					return "", nil, false
				}
				b.WriteString(" " + fields)
			}
			b.WriteByte(' ')
			i = j + len(quote)
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String(), literals, true
}

// isFString reports that the text before a quote ends in an f or t prefix.
func isFString(before string) bool {
	k := len(before)
	for k > 0 && isAlnum(before[k-1]) {
		k--
	}
	return strings.ContainsAny(before[k:], "fFtT") && len(before)-k <= 2
}

// fStringFields is the code inside an f-string's {…} fields.
func fStringFields(lit string) (string, bool) {
	var b strings.Builder
	depth := 0
	for i := 0; i < len(lit); i++ {
		c := lit[i]
		switch {
		case depth == 0 && (c == '{' || c == '}') && i+1 < len(lit) && lit[i+1] == c:
			i++ // a literal brace
		case c == '{':
			depth++
			b.WriteByte(' ')
		case c == '}':
			if depth == 0 {
				return "", false
			}
			depth--
			b.WriteByte(' ')
		case depth > 0:
			if strings.IndexByte("'\"#\\", c) >= 0 {
				return "", false
			}
			b.WriteByte(c)
		}
	}
	return b.String(), depth == 0
}
