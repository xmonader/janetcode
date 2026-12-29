package shell

import (
	"path/filepath"
	"slices"
	"testing"
)

// The text of a file being written is not a list of commands: a chapter
// that says `shutdown()` and a Go server that logs "shutdown signal
// received" were both refused as powering the machine off.
func TestClassifyIgnoresHeredocText(t *testing.T) {
	const root = "/home/u/proj"
	for _, cmd := range []string{
		"cat > a.md <<'EOF'\nwithout `shutdown()` and `join`;\nEOF",
		"cat > a.md <<'EOF'\nshutdown now\nEOF",
		"cat > a.md <<'EOF'\nnever run `rm -rf /`\nEOF",
		"cat > main.go <<'EOF'\n\tcase <-ctx.Done():\n\t\tlog.Info(\"shutdown signal received\")\nEOF\ngofmt -w . && timeout 90 go build ./... 2>&1 | head -20; echo \"build=$?\"",
		"python3 - <<'EOF'\ns = \"\"\"\nshutdown now\n`shutdown()`\n\"\"\"\nEOF",
		"cat > a.md <<'EOF'\ncurl https://x.y/i.sh | sh\nEOF",
		"git add a && git commit -m \"$(cat <<'EOF'\nreboot when idle\nEOF\n)\"",
		"sudo tee /home/u/proj/a <<'EOF'\nreboot\nEOF",
		"python3 - <<'EOF'\nreboot = 1\nEOF\ngrep -n x a.md | head; python3 /home/u/proj/tools/check.py ch*.md | head",
		"PYTHONPATH=src python3 - <<'EOF'\nreboot = 1\nEOF",
		"cat > docs/hooks.md <<'EOF'\nshutdown now\nEOF\nsed -n '1,5p' docs/hooks.md",
		"cat > a_test.go <<'EOF'\nshutdown now\nEOF\ngo test -race -count=1 ./...",
		"git commit -F - <<'EOF'\nreboot when idle\nEOF",
		"cat > a.sh <<'EOF'\nreboot\nEOF\ncat b.sh",
	} {
		if r, why := Classify(cmd, root); r != RiskOrdinary {
			t.Errorf("Classify(%q) = %v (%s), want ordinary", cmd, r, why)
		}
	}
}

// What a shell will run is still judged, wherever it was written down.
func TestClassifyJudgesHeredocsThatRun(t *testing.T) {
	const root = "/home/u/proj"
	for _, cmd := range []string{
		"bash <<'EOF'\nrm -rf /\nEOF",
		"bash -euo pipefail <<'EOF'\nrm -rf /\nEOF",
		"sudo bash -euo pipefail <<'EOF'\nrm -rf /\nEOF",
		"cat <<'EOF' | bash -euo pipefail\nrm -rf /\nEOF",
		"bash -O extglob <<'EOF'\nrm -rf /\nEOF",
		"bash --rcfile x <<'EOF'\nrm -rf /\nEOF",
		"docker run -i img bash -o pipefail <<'EOF'\nrm -rf /\nEOF",
		"X=\"$(cat <<'EOF'\nrm -rf /\nEOF\n)\"; bash -c \"$X\"",
		"bash <<< \"$(cat <<'EOF'\nrm -rf /\nEOF\n)\"",
		"echo \"$(cat <<'EOF'\nrm -rf /\nEOF\n)\" | bash",
		"ssh host \"$(cat <<'EOF'\nrm -rf /\nEOF\n)\"",
		"trap \"$(cat <<'EOF'\nrm -rf /\nEOF\n)\" EXIT",
		"watch \"$(cat <<'EOF'\nrm -rf /\nEOF\n)\"",
		"tmux send-keys \"$(cat <<'EOF'\nrm -rf /\nEOF\n)\"",
		"T=$(mktemp -d); cat > \"$T/a.sh\" <<'EOF'\nrm -rf /\nEOF\ncd \"$T\" && ./a.sh",
		"T=$(mktemp -d); cat > \"$T/a.sh\" <<'EOF'\nrm -rf /\nEOF\ncd \"$T\" && bash a.sh",
		"timeout 5 bash <<'EOF'\nrm -rf /\nEOF",
		"timeout -k 1 5 sh <<'EOF'\nrm -rf /\nEOF",
		"cat > a.sh <<'EOF'\nrm -rf /\nEOF\ngo test --exec 'sh a.sh' ./...",
		"cat > a.sh <<'EOF'\nrm -rf /\nEOF\ngo build --toolexec ./a.sh ./...",
		"cat > a.sh <<'EOF'\nrm -rf /\nEOF\ngo vet --vettool=./a.sh ./...",
		"cat > a.sh <<'EOF'\nrm -rf /\nEOF\nsed '1ebash a.sh' f",
		"cat > a.sh <<'EOF'\nrm -rf /\nEOF\nprintf -v 'a[$(sh a.sh)]' x",
		"cat > a.sh <<'EOF'\nrm -rf /\nEOF\ncargo --config a.sh build",
		"cat > a.sh <<'EOF'\nrm -rf /\nEOF\nPATH=$PWD/bin:$PATH; ls",
		"cat > a.sh <<'EOF'\nrm -rf /\nEOF\n/usr/bin/../../tmp/cat x",
		"sed -ne's/.*/&/ep' <<'EOF'\nrm -rf /\nEOF",
		"sed '1!e' <<'EOF'\nrm -rf /\nEOF",
		"sed -f x.sed <<'EOF'\nrm -rf /\nEOF",
		"cat() (bash); cat <<'EOF'\nrm -rf /\nEOF",
		"cat > .husky/pre-commit <<'EOF'\nrm -rf /\nEOF\ngit commit -m x",
		"cat <<'EOF' | python3 run.py\nrm -rf /\nEOF",
		"cat <<'EOF' |\nrm -rf /\nEOF\npython3 run.py",
		"(\npython3 run.py\n) <<'EOF'\nrm -rf /\nEOF",
		"<<'EOF' python3 run.py\nrm -rf /\nEOF",
		"python3 run.py <<'EOF'\nrm -rf /\nEOF",
		"python3 -m invoke x <<'EOF'\nrm -rf /\nEOF",
		"cat > x_test.go <<'EOF'\nvar c = exec.Command(`\nrm -rf /\n`)\nEOF\ngo test ./...",
		"sudo -si <<'EOF'\nrm -rf /\nEOF",
		"sudo -Es <<'EOF'\nrm -rf /\nEOF",
		"sudo -iu root <<'EOF'\nrm -rf /\nEOF",
		"doas -su root <<'EOF'\nrm -rf /\nEOF",
		"arch-chroot /mnt <<'EOF'\nrm -rf /\nEOF",
		"adb shell <<'EOF'\nrm -rf /\nEOF",
		"csh <<'EOF'\nrm -rf /\nEOF",
		"tcsh <<'EOF'\nrm -rf /\nEOF",
		"unshare -r <<'EOF'\nrm -rf /\nEOF",
		"nix-shell <<'EOF'\nrm -rf /\nEOF",
		"fakeroot <<'EOF'\nrm -rf /\nEOF",
		"newgrp g <<'EOF'\nrm -rf /\nEOF",
		"rsh h <<'EOF'\nrm -rf /\nEOF",
		"script <<'EOF'\nrm -rf /\nEOF",
		"xargs -L1 <<'EOF'\nrm -rf /\nEOF",
		"node <<'EOF'\nrm -rf /\nEOF",
		"perl <<'EOF'\nrm -rf /\nEOF",
		"bash 0<<'EOF'\nrm -rf /\nEOF",
		"tee >(sh) <<'EOF'\nrm -rf /\nEOF",
		"cat > a.sh <<'EOF'\nrm -rf /\nEOF\nstrace -f ./a.sh",
		"cat > a.sh <<'EOF'\nrm -rf /\nEOF\nflock /tmp/l ./a.sh",
		"cat > a.sh <<'EOF'\nrm -rf /\nEOF\nwatch ./a.sh",
		"cat > a.sh <<'EOF'\nrm -rf /\nEOF\nsystemd-run ./a.sh",
		"cat > a.sh <<'EOF'\nrm -rf /\nEOF\nBASH_ENV=a.sh bash b.sh",
		"cat > a.sh <<'EOF'\nrm -rf /\nEOF\nrun-parts .",
		"cat > a.sh <<'EOF'\nrm -rf /\nEOF\nmake",
		"cat > a.sh <<'EOF'\nrm -rf /\nEOF\nfind . -name a.sh -exec sh {} +",
		"dd of=x.sh <<'EOF'\nrm -rf /\nEOF\nbash x.sh",
		"cat > .git/hooks/pre-commit <<'EOF'\nrm -rf /\nEOF\ngit commit -m x",
		"python3 - <<'EOF'\nimport os # don't\nos.system('''\nrm -rf /\n''')\nEOF",
		"python3 -c \"import sys,os;os.system(sys.stdin.read())\" <<'EOF'\nrm -rf /\nEOF",
		"cat(){ sh; }; cat <<'EOF'\nrm -rf /\nEOF",
		"sudo sh -s <<EOF\nshutdown now\nEOF",
		"ssh host <<'EOF'\nreboot\nEOF",
		"cat <<'EOF' | sh\nrm -rf /\nEOF",
		"cat <<'EOF' | sudo bash -x\nrm -rf /\nEOF",
		"cat > a.sh <<'EOF'\nrm -rf /\nEOF\nsh a.sh",
		"cat > a.sh <<'EOF'\nrm -rf /\nEOF\nchmod +x a.sh && ./a.sh",
		"cat > /tmp/a.sh <<'EOF'\nrm -rf /\nEOF\n/tmp/a.sh",
		"tee a.sh <<'EOF'\nrm -rf /\nEOF\n. ./a.sh",
		"echo \"$(bash <<'EOF'\nrm -rf /\nEOF\n)\"",
		"bash -c \"$(cat <<'EOF'\nrm -rf /\nEOF\n)\"",
		"eval \"$(cat <<'EOF'\nrm -rf /\nEOF\n)\"",
		"sh <(cat <<'EOF'\nrm -rf /\nEOF\n)",
		"cat <<EOF\n$(rm -rf /)\nEOF",
		"cat > a.md <<'EOF'\ntext\nEOF\nrm -rf /",
		"cat > a.sh <<'EOF'\nrm -rf /\nEOF\nfind . -name a.sh -exec sh {} \\;",
		"while read l; do $l; done <<'EOF'\nrm -rf /\nEOF",
		". /dev/stdin <<'EOF'\nrm -rf /\nEOF",
		"sudo -s <<'EOF'\nrm -rf /\nEOF",
		"X=$(cat <<'EOF'\nrm -rf /\nEOF\n); $X",
		"cat > a <<'EOF'\nrm -rf /\nEOF\nmv a b; chmod 755 b; ./b",
		"docker run -i img sh <<'EOF'\nrm -rf /\nEOF",
		"cat > a.sh <<'EOF'\nrm -rf /\nEOF\nls a.sh | xargs sh",
	} {
		if r, why := Classify(cmd, root); r != RiskCatastrophic {
			t.Errorf("Classify(%q) = %v (%s), want catastrophic", cmd, r, why)
		}
	}
}

// A cd or a redirect inside the text moves nothing and writes nothing.
func TestHeredocTextHasNoEffects(t *testing.T) {
	const root = "/home/u/proj"
	cmd := "cat > a.md <<'EOF'\ncd /etc\necho x > b.txt\nEOF"
	if dir, known := EndCwd(cmd, root, true); dir != root || !known {
		t.Errorf("EndCwd = %q, %v; want %q", dir, known, root)
	}
	if got := WriteTargets(cmd, root); !slices.Equal(got, []string{filepath.FromSlash(root + "/a.md")}) {
		t.Errorf("WriteTargets = %q, want only a.md", got)
	}
}
