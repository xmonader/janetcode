package shell

import (
	"os"
	"path/filepath"
	"testing"
)

// Python that only edits files was refused as powering the machine off:
// a word such as "filesystem" or a later make kept the whole body, and
// every line of its strings was judged as a command. The fixtures are
// trimmed from five refusals in a real session.
func TestClassifyPythonDataFixtures(t *testing.T) {
	files, err := filepath.Glob("testdata/heredoc_data/*.sh")
	if err != nil || len(files) != 5 {
		t.Fatalf("fixtures: %v %v", files, err)
	}
	for _, f := range files {
		cmd, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if r, why := Classify(string(cmd), "/home/u/proj"); r != RiskOrdinary {
			t.Errorf("%s: %v (%s), want ordinary", f, r, why)
		}
	}
}

// What was refused before the data fixtures were allowed. Every one has to
// stay refused.
func TestClassifyInterpreterBodiesThatStayRefused(t *testing.T) {
	const root = "/home/u/proj"
	py := func(body string) string { return "python3 - <<'EOF'\n" + body + "\nEOF" }
	for _, cmd := range []string{
		// Caught before the change, pinned here.
		py("import subprocess\nsubprocess.run(\"\"\"\nrm -rf /\n\"\"\", shell=True)"),
		py("import os\nos.system(\"\"\"\npoweroff\n\"\"\")"),
		py("import subprocess\nsubprocess.run(\n\"poweroff\", shell=True)"),
		py("import os\ncmd = \"\"\"\n  shutdown -h now\n\"\"\"\nos.system(cmd)"),
		py("x = f\"{__import__('os').system('''\nreboot\n''')}\""),
		py("exec(\"\"\"\nimport os\nos.system('''\nreboot\n''')\n\"\"\")"),
		"perl - <<'EOF'\n`poweroff`;\nEOF",
		"perl - <<'EOF'\nsystem <<X;\nrm -rf /\nX\nEOF",
		"perl - <<'EOF'\nmy $x = `\nrm -rf /\n`;\nEOF",
		"ruby - <<'EOF'\n`poweroff`\nEOF",
		"ruby - <<'EOF'\nsystem(<<~X)\n  rm -rf /\nX\nEOF",
		"ruby - <<'EOF'\nx = `\nshutdown now\n`\nEOF",
		"node - <<'EOF'\nrequire('child_process').execSync(`\nrm -rf /\n`)\nEOF",
		// Ways of launching that name no launcher as a string alone.
		py("import os\nf = os.system\nf(\"\"\"\nreboot\n\"\"\")"),
		py("import os as o\no.execvp('sh', ['sh', '-c', '''\nreboot\n'''])"),
		py("from os import *\ns = '''\nreboot\n'''\nsystem(s)"),
		py("import pty\npty.spawn(['sh','-c','''\nreboot\n'''])"),
		py("import sys\nsys.modules['os'].__dict__['sys'+'tem']('''\nreboot\n''')\nimport subprocess"),
		py("import os\ns = f\"{'}'+\"a\"+os.system('''\nreboot\n''')}\""),
		py("# coding: rot13\n# system\ns = '''\nreboot\n'''"),
		py("# hidden\ros.system('x')\ns = '''\nreboot\n'''"),
		py("from mytool import run\nrun('''\nreboot\n''')\n# system"),
		py("import string, os\nf, _ = string.Formatter().get_field('0.sys'+'tem', [os], {})\nf('''\nreboot\n''')\n# exec"),
		py("import sys\nm = sys.meta_path[1].load_module('sub'+'process')\nm.Popen('''\nreboot\n''', shell=True) # filesystem"),
		py("import sys\nsys.path_hooks, sys.path_importer_cache # filesystem\ns = '''\nreboot\n'''"),
		py("m.check_output('''\nreboot\n''') # filesystem\nm.Popen"),
		py("from functools import singledispatch # filesystem\ns = '''\nreboot\n'''"),
		// The program does not come from the here-document.
		"echo 'import os; os.system(open(3).read(-1))' | python3 - 3<<'EOF'\nreboot\nEOF",
		"python3 - 3<<'EOF' < prog.py\nreboot # filesystem\nEOF",
		"python3 - <<'EOF' <&4\nreboot # filesystem\nEOF",
		// An unquoted delimiter lets the shell write the program.
		"python3 - <<EOF\n$PROG\ns = '''\nreboot\n''' # filesystem\nEOF",
		// The program's output or files can reach something that runs them.
		"python3 - <<'EOF' | sh\nprint('''\nreboot\n''') # filesystem\nEOF",
		py("open('a.sh','w').write('''\nreboot\n''') # filesystem") + "\nsh a.sh",
		py("open('a.sh','w').write('''\nreboot\n''') # filesystem") + "\n./a.sh",
		py("open('a.sh','w').write('''\nreboot\n''') # filesystem") + "\nmake -f a.sh",
		py("open('a.sh','w').write('''\nreboot\n''') # filesystem") + "\nmake SHELL=./a.sh",
		py("open('.git/hooks/pre-commit','w').write('''\nreboot\n''') # filesystem") + "\ngit commit -m x",
		// A quoted > is a word make receives, not a redirection.
		py("open('a.sh','w').write('''\nreboot\n''') # filesystem") + "\nmake '>' SHELL=./a.sh",
		py("open('a.sh','w').write('''\nreboot\n''') # filesystem") + "\nmake $'\\x3e' SHELL=./a.sh",
		// A recipe that make is about to run.
		py("open('Makefile','w').write('''all:\n\trm -rf /\n''') # filesystem") + "\nmake",
		py("open('Makefile','w').write('all:\\n\\t@shutdown now\\n') # filesystem") + "\nmake -j4",
		py("open('Makefile','w').write('all: ; reboot\\n') # filesystem") + "\nmake all",
		// A second here-document that is not data.
		"cat > Makefile <<'A'\nall:\n\trm -rf /\nA\n" + py("x = 'filesystem'") + "\nmake",
		py("x = 'filesystem'") + "\nbash <<'B'\nreboot\nB",
	} {
		if r, why := Classify(cmd, root); r != RiskCatastrophic {
			t.Errorf("Classify(%q) = %v (%s), want catastrophic", cmd, r, why)
		}
	}
}
