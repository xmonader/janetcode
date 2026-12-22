package shell

import (
	"slices"
	"strings"
)

// outputOptions are the options of a command whose argument is a path it
// writes. Only options that certainly take one are listed: curl's -O takes
// none and wget's -O does, so guessing from the letter would judge the URL
// after `curl -O https://...` as a file.
type outputOptions struct {
	// short are the letters whose argument is written, and takes the other
	// letters that have an argument: in a cluster the first letter that has
	// one takes the rest of the word, or else the next word.
	short, takes string
	// alone means the short options do not cluster: -o x or -ox, no more.
	alone bool
	// long are the long names, which may be shortened, and except the names
	// that look like a shortened one but are an option of their own.
	long, except []string
}

var compilerOutput = outputOptions{short: "o", alone: true}

var outputFlags = map[string]outputOptions{
	"cc": compilerOutput, "gcc": compilerOutput, "g++": compilerOutput,
	"clang": compilerOutput, "clang++": compilerOutput, "c++": compilerOutput,
	"rustc": compilerOutput, "ld": compilerOutput, "objcopy": compilerOutput,
	"gzip": compilerOutput, "ffmpeg": compilerOutput,
	"curl": {
		short: "ocD", takes: "AbCdeEFhHKmPQrtTuUwxXyYz",
		long:   []string{"--output", "--output-dir", "--cookie-jar", "--dump-header", "--trace", "--trace-ascii", "--stderr", "--etag-save", "--libcurl"},
		except: []string{"--cookie"},
	},
	"wget": {
		short: "OoaP", takes: "ABDeIilQRtTUwX",
		long: []string{"--output-document", "--output-file", "--append-output", "--directory-prefix"},
	},
	"sort":    {short: "o", takes: "kStT", long: []string{"--output"}},
	"cp":      {short: "t", takes: "S", long: []string{"--target-directory"}},
	"mv":      {short: "t", takes: "S", long: []string{"--target-directory"}},
	"ln":      {short: "t", takes: "S", long: []string{"--target-directory"}},
	"install": {short: "t", takes: "gmoS", long: []string{"--target-directory"}},
	"time":    {short: "o", takes: "f", long: []string{"--output"}},
	"git":     {long: []string{"--output"}, except: []string{"--o", "--ou"}},
	"rsync":   {long: []string{"--log-file", "--backup-dir", "--partial-dir", "--temp-dir", "--write-batch", "--only-write-batch"}},
}

// outputPaths returns the paths a command's output options name. An output
// option names a write target as plainly as cp's second argument or a >
// does, and until this was read, `go build -o ~/bin/svc-lint` was graded
// ordinary, which is how two recorded eval runs installed a binary into
// the user's home without the guard ever looking. A - is standard output.
func outputPaths(toks []string) []string {
	var out []string
	add := func(p string) {
		if p != "" && p != "-" {
			out = append(out, p)
		}
	}
	args := toks[1:]
	switch toks[0] {
	case "dd":
		for _, a := range args {
			if p, ok := strings.CutPrefix(a, "of="); ok {
				add(p)
			}
		}
		return out
	case "go":
		// The flag package's spellings: -o x, -o=x, --o=x. Any other word
		// that starts with -o is another flag (-overlay).
		for i, a := range args {
			name, v, has := strings.Cut(strings.TrimPrefix(a, "-"), "=")
			if !strings.HasPrefix(a, "-") || strings.TrimPrefix(name, "-") != "o" {
				continue
			}
			if !has && i+1 < len(args) {
				v = args[i+1]
			}
			add(v)
		}
		return out
	}
	opts, ok := outputFlags[toks[0]]
	if !ok {
		return nil
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() string {
			if i++; i < len(args) {
				return args[i]
			}
			return ""
		}
		switch {
		case a == "--":
			return out
		case strings.HasPrefix(a, "--"):
			name, v, has := strings.Cut(a, "=")
			if !shortens(name, opts.long) || slices.Contains(opts.except, name) {
				continue
			}
			if !has {
				v = next()
			}
			add(v)
		case len(a) < 2 || a[0] != '-':
		case opts.alone:
			if a == "-"+opts.short {
				add(next())
			} else if v, ok := strings.CutPrefix(a, "-"+opts.short); ok {
				add(v)
			}
		default:
			for j := 1; j < len(a); j++ {
				if toks[0] == "wget" && a[j] == 'n' {
					j++ // -nv, -nc: one option of two letters
					continue
				}
				written := strings.IndexByte(opts.short, a[j]) >= 0
				if !written && strings.IndexByte(opts.takes, a[j]) < 0 {
					continue
				}
				v := a[j+1:]
				if v == "" {
					v = next()
				}
				if written {
					add(v)
				}
				break
			}
		}
	}
	return out
}

// shortens reports whether name is one of the long options, or the start
// of one: the GNU tools and curl take --outp for --output.
func shortens(name string, long []string) bool {
	return len(name) > 2 && slices.ContainsFunc(long, func(l string) bool { return strings.HasPrefix(l, name) })
}

// maxBraceWords bounds what one word's braces are expanded to.
const maxBraceWords = 256

// commandArgs is a segment's words as the command gets them: Words, with
// brace expansion done. `rm -rf {/etc/x,/etc/y}` removes two paths, and was
// judged as removing one file with a strange name. ok is false when a word
// expands to more than maxBraceWords, and is then left as it was.
func commandArgs(seg string) (words []string, ok bool) {
	plain := Words(seg)
	if !strings.Contains(seg, "{") {
		return plain, true
	}
	ok = true
	kind := lexPiece(seg).kind
	start, n := -1, 0
	end := func(i int) {
		if start < 0 {
			return
		}
		// The words are the same ones Words found, in the same order.
		if w, more := expandBraces(seg[start:i], kind[start:i]); !more {
			ok = false
			words = append(words, plain[n])
		} else if w == nil {
			words = append(words, plain[n])
		} else {
			words = append(words, w...)
		}
		start, n = -1, n+1
	}
	for i := range len(seg) {
		if kind[i] == lexPlain && (seg[i] == ' ' || seg[i] == '\t') {
			end(i)
		} else if start < 0 && kind[i] != lexJoin {
			start = i
		}
	}
	end(len(seg))
	return words, ok
}

// expandBraces expands one word, still quoted. It returns nil when the
// word has no brace the shell expands, and false when there are too many.
func expandBraces(w string, kind []lexKind) ([]string, bool) {
	type brace struct {
		end    int
		commas []int
	}
	braces := map[int]*brace{}
	var open []int
	found := false
	for i := range len(w) {
		if kind[i] != lexPlain {
			continue
		}
		switch w[i] {
		case '{':
			braces[i] = &brace{}
			open = append(open, i)
		case ',':
			if len(open) > 0 {
				b := braces[open[len(open)-1]]
				b.commas = append(b.commas, i)
			}
		case '}':
			if len(open) == 0 {
				continue
			}
			at := open[len(open)-1]
			open = open[:len(open)-1]
			braces[at].end = i
			found = found || len(braces[at].commas) > 0 || sequence(w[at+1:i]) != nil
		}
	}
	if !found {
		return nil, true
	}
	ok := true
	var expand func(from, to int) []string
	expand = func(from, to int) []string {
		out := []string{""}
		times := func(alts []string) {
			if len(out)*len(alts) > maxBraceWords {
				ok = false
				return
			}
			var next []string
			for _, a := range out {
				for _, b := range alts {
					next = append(next, a+b)
				}
			}
			out = next
		}
		for i := from; i < to && ok; {
			b := braces[i]
			if b == nil || b.end == 0 {
				j := i + 1
				for j < to && braces[j] == nil {
					j++
				}
				times([]string{w[i:j]})
				i = j
				continue
			}
			alts := sequence(w[i+1 : b.end])
			if len(b.commas) > 0 {
				alts = nil
				last := i + 1
				for _, c := range append(slices.Clone(b.commas), b.end) {
					alts = append(alts, expand(last, c)...)
					last = c + 1
				}
			} else if alts == nil {
				for _, in := range expand(i+1, b.end) {
					alts = append(alts, "{"+in+"}")
				}
			}
			times(alts)
			i = b.end + 1
		}
		return out
	}
	var words []string
	for _, x := range expand(0, len(w)) {
		words = append(words, Words(x)...)
	}
	return words, ok
}

// sequence is what the inside of a {a..e} or {1..9} brace stands for, nil
// when it is neither. Of numbers only the ends are given: which digits
// stand between them changes no judgement.
func sequence(s string) []string {
	from, to, ok := strings.Cut(s, "..")
	to, _, _ = strings.Cut(to, "..") // a step
	switch {
	case !ok || from == "" || to == "":
		return nil
	case strings.Trim(from, "-0123456789") == "" && strings.Trim(to, "-0123456789") == "":
		return []string{from, to}
	case len(from) != 1 || len(to) != 1 || from[0] >= 0x80 || to[0] >= 0x80:
		return nil
	}
	a, b := min(from[0], to[0]), max(from[0], to[0])
	var out []string
	for c := int(a); c <= int(b); c++ {
		out = append(out, string(rune(c)))
	}
	return out
}
