package shell

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestChangesFindsACommandThatWouldChangeTheKeptTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX command lines")
	}
	base := t.TempDir()
	proj, co := filepath.Join(base, "proj"), filepath.Join(base, "co")
	for _, d := range []string{proj + "/src", proj + "/node_modules", co + "/src"} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for link, to := range map[string]string{co + "/way": proj, co + "/deps": proj + "/node_modules"} {
		if err := os.Symlink(to, link); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", base)
	t.Setenv("USERPROFILE", base) // the home directory on Windows
	for _, cmd := range []string{
		"cd P && pytest",
		"cd P/src; ls",
		"cd ../proj && npm test",
		"pushd P",
		"git -C P status",
		"git -CP add .",
		"git --git-dir=P/.git log",
		"git --work-tree P checkout -- .",
		"GIT_DIR=P/.git git stash",
		"make -C P",
		"tar -xf a.tar -C P",
		"patch -d P < x.diff",
		"echo hi > P/a",
		"echo hi >> ../proj/a",
		"cat x | tee P/a",
		"cp a P/a",
		"cp a b c P/src",
		"cp -t P/src a b",
		"mv P/a ./a",
		"mv a P/a",
		"rm -rf P/src",
		"rm P/*.py",
		"sed -i s/a/b/ P/a",
		"touch ~/proj/a",
		"touch $HOME/proj/a",
		"mkdir -p P/new/dir",
		"ln -s x P/x",
		"echo x > way/a",
		"echo x > deps/a",
		"sh -c 'echo x > P/a'",
		"sudo rm P/a",
		"env -C P make",
		"env A=1 cp a P/a",
		"find P -name '*.pyc' -delete",
		"find P -type f -exec sed -i s/a/b/ {} +",
		"go build -o P/bin/x ./...",
		"x=$(echo y > P/a)",
		"true && { echo x > P/a; }",
	} {
		cmd = strings.ReplaceAll(cmd, "P", proj)
		if _, ok := Changes(cmd, co, proj); !ok {
			t.Errorf("let through: %s", cmd)
		}
	}
	for _, cmd := range []string{
		"cat P/a",
		"ls -la P/src | head",
		"grep -r x P",
		"P/.venv/bin/python -m pytest",
		"P/node_modules/.bin/jest src",
		"NODE_PATH=P/node_modules node x.js",
		"cp P/a ./a",
		"cp -r P/src .",
		"ln -s P/node_modules node_modules",
		"rm deps",
		"mv deps deps.old",
		"diff -u P/a a",
		"find P -name '*.go' -exec grep -l x {} +",
		"tar -czf out.tgz -C P src",
		"git status && git diff HEAD",
		"git log --oneline -- src",
		"cd src && echo x > a",
		"echo x > a; rm -rf build/*",
		"echo P > notes.txt",
		"echo 'rm -rf P/a'",
		"go test ./... > /dev/null 2>&1",
		"cd /tmp && echo x > y",
	} {
		cmd = strings.ReplaceAll(cmd, "P", proj)
		if p, ok := Changes(cmd, co, proj); ok {
			t.Errorf("refused over %s: %s", p, cmd)
		}
	}
	// A checkout that lies inside the tree it keeps is still its own.
	inner := filepath.Join(proj, ".wt")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	if p, ok := Changes("echo x > a && cd . && rm b", inner, proj); ok {
		t.Errorf("refused its own checkout: %s", p)
	}
}
