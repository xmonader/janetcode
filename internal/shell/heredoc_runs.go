package shell

import (
	"path"
	"slices"
	"strings"
)

// commandText is a command line with the here-documents that are only
// text taken out: the source file `cat > main.go <<'EOF'` writes, a
// commit message, the Python `python3 - <<'EOF'` reads. Judging those
// line by line as commands refused a chapter that said `shutdown()` as
// powering the machine off. When something on the line may hand the text
// to a shell the line comes back whole, and every line of it is judged.
func commandText(command string) string {
	stripped := StripHeredocs(command)
	if stripped == command || runsHeredocText(stripped) {
		return command
	}
	return stripped
}

// scriptShells run a script file they are given, or their stdin.
var scriptShells = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "ash": true, "fish": true, "mksh": true, "rbash": true,
}

// textRunners run text they are handed some other way than as a script
// named on the line, so a here-document beside one is always judged.
// perl, ruby and php are here because a backtick in their code is a
// shell command.
var textRunners = map[string]bool{
	"eval": true, "ssh": true, "su": true, "at": true, "batch": true, "crontab": true, "parallel": true,
	"chroot": true, "nsenter": true, "perl": true, "ruby": true, "php": true,
}

// runsHeredocText reports whether a line, its here-documents already
// taken out, could run what they held: a shell reading stdin or a string,
// a runner from textRunners, a command the line does not spell out, or a
// file the line writes and then runs or makes executable.
func runsHeredocText(stripped string) bool {
	written := map[string]bool{}
	for _, t := range WriteTargets(stripped, "/") {
		written[path.Base(t)] = true
	}
	lines := []string{stripped}
	for i := 0; i < len(lines); i++ {
		if i >= 64 {
			return true
		}
		lines = append(lines, substitutions(lines[i])...)
		for _, seg := range Segments(lines[i]) {
			if segmentRunsText(Words(seg), ArgvOf(seg), written) {
				return true
			}
		}
	}
	return false
}

func segmentRunsText(words, argv []string, written map[string]bool) bool {
	isWritten := func(w string) bool { return written[path.Base(w)] }
	for i, w := range words {
		switch name := path.Base(w); {
		case textRunners[name]:
			return true
		case name == "sudo" || name == "doas":
			if slices.ContainsFunc(words[i+1:], func(f string) bool { return f == "-s" || f == "-i" || f == "--shell" || f == "--login" }) {
				return true
			}
		case scriptShells[name]:
			if shellRunsText(words[i+1:], isWritten) {
				return true
			}
		}
	}
	if len(argv) == 0 {
		return false
	}
	switch argv[0] {
	case ".", "source":
		return shellRunsText(argv[1:], isWritten)
	case "chmod":
		return slices.ContainsFunc(argv[1:], isWritten)
	}
	return isWritten(argv[0]) || strings.ContainsAny(argv[0], "$`")
}

// shellRunsText reports whether a shell started with args may run the
// here-document's text. It does not when args name some other script.
func shellRunsText(args []string, isWritten func(string) bool) bool {
	if slices.ContainsFunc(args, isWritten) {
		return true
	}
	for _, a := range args {
		if strings.HasPrefix(a, "-") || strings.HasPrefix(a, "+") {
			if !strings.HasPrefix(a, "--") && strings.ContainsAny(a, "cs") {
				return true
			}
			continue
		}
		return strings.ContainsAny(a, "$`*?[{<>") || strings.HasPrefix(a, "/dev/") || strings.HasPrefix(a, "/proc/")
	}
	return true
}
