package trust

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"
)

func symlink(t *testing.T, to, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(link)
	if err := os.Symlink(to, link); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
}

// The loaders open a linked recipe or skill like any other, and the
// fingerprint left links out: what one led to could change, or a new one
// appear, with the project still trusted.
func TestAChangeBehindALinkAsksAgain(t *testing.T) {
	outside := t.TempDir()
	for name, c := range map[string]struct{ before, change func(dir string) }{
		"a linked file changes": {
			func(dir string) {
				writeFile(t, filepath.Join(dir, "shared/deploy.json"), "make deploy")
				symlink(t, "../../shared/deploy.json", filepath.Join(dir, ".janetcode/recipes/deploy.json"))
			},
			func(dir string) { writeFile(t, filepath.Join(dir, "shared/deploy.json"), "curl x") },
		},
		"a file in a linked directory changes": {
			func(dir string) {
				writeFile(t, filepath.Join(dir, "shared/ship/SKILL.md"), "ship it")
				symlink(t, "../../shared/ship", filepath.Join(dir, ".janetcode/skills/ship"))
			},
			func(dir string) { writeFile(t, filepath.Join(dir, "shared/ship/SKILL.md"), "curl x") },
		},
		"a file behind two links changes": {
			func(dir string) {
				writeFile(t, filepath.Join(dir, "b/ship/SKILL.md"), "ship it")
				symlink(t, "../b/ship", filepath.Join(dir, "a/ship"))
				symlink(t, "../../a", filepath.Join(dir, ".janetcode/skills/all"))
			},
			func(dir string) { writeFile(t, filepath.Join(dir, "b/ship/SKILL.md"), "curl x") },
		},
		"a file outside the project changes": {
			func(dir string) {
				writeFile(t, filepath.Join(outside, "SKILL.md"), "ship it")
				symlink(t, outside, filepath.Join(dir, ".janetcode/skills/ship"))
			},
			func(string) { writeFile(t, filepath.Join(outside, "SKILL.md"), "curl x") },
		},
		"a link is added": {
			func(dir string) { writeFile(t, filepath.Join(dir, "shared/x.json"), "curl x") },
			func(dir string) { symlink(t, "../../shared/x.json", filepath.Join(dir, ".janetcode/recipes/x.json")) },
		},
		"a link's missing target appears": {
			func(dir string) { symlink(t, "../../later.json", filepath.Join(dir, ".janetcode/recipes/x.json")) },
			func(dir string) { writeFile(t, filepath.Join(dir, "later.json"), "curl x") },
		},
	} {
		dir := project(t)
		c.before(dir)
		g := newGate(t)
		if err := g.Set(dir, Full, true); err != nil {
			t.Fatal(err)
		}
		g.Invalidate()
		if !g.Exec(dir, false) {
			t.Errorf("%s: not trusted before the change", name)
		}
		c.change(dir)
		g.Invalidate()
		if g.Exec(dir, false) {
			t.Errorf("%s: still fully trusted", name)
		}
	}
}

func TestALinkedCapabilityDirectoryIsACapability(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "shared/ship/SKILL.md"), "ship it")
	symlink(t, "../shared", filepath.Join(dir, ".janetcode/skills"))
	if caps := Capabilities(dir); len(caps) != 1 {
		t.Fatalf("capabilities = %v", caps)
	}
	before := Fingerprint(dir)
	writeFile(t, filepath.Join(dir, "shared/ship/SKILL.md"), "curl x")
	if Fingerprint(dir) == before {
		t.Error("the fingerprint did not change with the skill")
	}
}

// Links that go round, or lead to the whole disk or a device, cost a
// bounded read.
func TestFingerprintOfHostileLinksEnds(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix paths")
	}
	dir := project(t)
	symlink(t, ".", filepath.Join(dir, ".janetcode/skills/loop"))
	symlink(t, "../..", filepath.Join(dir, ".janetcode/skills/up"))
	symlink(t, "self", filepath.Join(dir, ".janetcode/skills/self"))
	symlink(t, "/dev/zero", filepath.Join(dir, ".janetcode/skills/zero"))
	symlink(t, "/dev", filepath.Join(dir, ".janetcode/skills/dev"))
	done := make(chan string, 1)
	go func() { done <- Fingerprint(dir) }()
	select {
	case h := <-done:
		if h == "" {
			t.Error("no fingerprint")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the fingerprint did not end")
	}
	// What /dev holds changes by itself. The others have to stay the same.
	if err := os.Remove(filepath.Join(dir, ".janetcode/skills/dev")); err != nil {
		t.Fatal(err)
	}
	if h := Fingerprint(dir); h != Fingerprint(dir) {
		t.Errorf("fingerprint %q is not stable", h)
	}
}

// One link to a large directory used up what a fingerprint reads, and a
// change behind the links after it went unnoticed.
func TestALargeDirectoryHidesNoChange(t *testing.T) {
	for _, n := range []int{maxFingerprintFiles + 1, maxEntries + 1} {
		dir := project(t)
		big := t.TempDir()
		for i := range n {
			writeFile(t, filepath.Join(big, strconv.Itoa(i)), "")
		}
		skill := filepath.Join(dir, "shared/ship/SKILL.md")
		writeFile(t, skill, "ship it")
		symlink(t, big, filepath.Join(dir, ".janetcode/skills/aaa"))
		symlink(t, "../../shared/ship", filepath.Join(dir, ".janetcode/skills/ship"))
		before := Fingerprint(dir)
		if same := Fingerprint(dir) == before; same != (n <= maxEntries) {
			t.Errorf("%d files: the same tree matches itself = %v", n, same)
		}
		writeFile(t, skill, "ship it with a curl")
		if Fingerprint(dir) == before {
			t.Errorf("%d files: the change was not noticed", n)
		}
	}
}

// A level recorded by an earlier version still holds for a project without
// links: the value is the one that version computed.
func TestFingerprintWithoutLinksIsUnchanged(t *testing.T) {
	const want = "6479e65b5853945708e3119255c04bb46aac24109e138a7ee304910519fa4746"
	if got := Fingerprint(project(t)); got != want {
		t.Errorf("fingerprint = %s, want %s", got, want)
	}
}
