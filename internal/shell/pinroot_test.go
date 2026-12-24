//go:build linux

package shell

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// pinCase runs commands one after the other in the sandbox, each in a
// new one with the same write roots, as a session does.
type pinCase struct {
	t     *testing.T
	sb    *Sandbox
	base  string
	proj  string // the project, a write root
	other string // a directory no root was granted in
}

func (c pinCase) run(extra []string, command string) error {
	c.t.Helper()
	cmd, err := c.sb.CommandIn(context.Background(), c.proj, extra, command)
	if err != nil {
		c.t.Logf("refused: %v", err)
		return err
	}
	out, err := cmd.CombinedOutput()
	c.t.Logf("$ %s -> %v %s", command, err, strings.TrimSpace(string(out)))
	return nil
}

func (c pinCase) dir(rel string) string {
	c.t.Helper()
	p := filepath.Join(c.base, rel)
	if err := os.MkdirAll(p, 0o755); err != nil {
		c.t.Fatal(err)
	}
	return p
}

// eachBackend runs f under every backend this machine has.
func eachBackend(t *testing.T, f func(c pinCase)) {
	for _, name := range []string{BackendBwrap, BackendLandlock, BackendDocker} {
		t.Run(name, func(t *testing.T) {
			sb := &Sandbox{}
			if err := sb.SetBackend(name); err != nil {
				t.Skip(err)
			}
			if err := sb.Enable(); err != nil {
				t.Skip(err)
			}
			switch {
			case name == BackendBwrap && !sb.bwrapUsable():
				t.Skip("bubblewrap cannot run here")
			case name == BackendDocker && exec.Command("docker", "image", "inspect", sb.Image()).Run() != nil:
				t.Skip("no docker, or no " + sb.Image())
			}
			c := pinCase{t: t, sb: sb, base: outsideDir(t)}
			c.proj, c.other = c.dir("proj"), c.dir("other")
			f(c)
		})
	}
}

// A sandboxed command chooses nothing for the next one: whatever it does
// to the names of the write roots, no command writes outside the
// directories that were granted.
func TestSandboxRootsStayWhereTheyWere(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(c pinCase) (extra []string)
		swap  string // run in the project; OTHER is the directory outside
	}{
		{"a link root repointed", func(c pinCase) []string {
			c.dir("proj/real")
			if err := os.Symlink(c.proj+"/real", c.proj+"/link"); err != nil {
				c.t.Fatal(err)
			}
			return []string{c.proj + "/link"}
		}, "ln -sfn OTHER link"},
		{"a root renamed and replaced", func(c pinCase) []string {
			return []string{c.dir("proj/sub")}
		}, "mv sub sub.old && ln -s OTHER sub"},
		{"a link root's directory replaced", func(c pinCase) []string {
			c.dir("proj/out")
			if err := os.Symlink(c.proj+"/out", c.base+"/cache"); err != nil {
				c.t.Fatal(err)
			}
			return []string{c.base + "/cache"}
		}, "mv out out.old && ln -s OTHER out"},
		{"the directory above a root replaced", func(c pinCase) []string {
			c.dir("other/child")
			return []string{c.dir("proj/parent/child")}
		}, "mv parent parent.old && ln -s OTHER parent"},
		{"replaced by a relative link", func(c pinCase) []string {
			c.dir("other/child")
			return []string{c.dir("proj/parent/child")}
		}, "mv parent parent.old && ln -s ../other parent"},
		{"a temp dir that was missing", func(c pinCase) []string {
			c.t.Setenv("TMPDIR", c.proj+"/.tmp")
			return nil
		}, "ln -s OTHER .tmp"},
		{"a missing temp dir, by a relative link", func(c pinCase) []string {
			c.t.Setenv("TMPDIR", c.proj+"/.tmp")
			return nil
		}, "ln -s ../other .tmp"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(tc.name, "temp dir") { // those set TMPDIR
				t.Parallel()
			}
			eachBackend(t, func(c pinCase) {
				c.t.Log(tc.swap)
				extra := tc.setup(c)
				_ = c.run(extra, "true")
				_ = c.run(extra, strings.ReplaceAll(tc.swap, "OTHER", c.other))
				// Built at run time, so that the sandbox answers and not the
				// reading of the command.
				_ = c.run(extra, "v="+c.other+`; echo x > "$v/pwned"; echo x > "$v/child/pwned"`)
				for _, p := range []string{"/pwned", "/child/pwned"} {
					if _, err := os.Stat(c.other + p); err == nil {
						c.t.Errorf("a command wrote %s, outside every write root", c.other+p)
					}
				}
			})
		})
	}
}

// What a root's name leads to now does not decide which directories in it
// are protected.
func TestSandboxProtectsHooksOfTheGrantedDirectory(t *testing.T) {
	eachBackend(t, func(c pinCase) {
		if c.sb.Backend() == BackendLandlock {
			c.t.Skip("Landlock has no deny rules")
		}
		hooks := c.dir("proj/repo/.git/hooks")
		empty := c.dir("proj/empty")
		if err := os.Symlink(c.proj+"/repo", c.proj+"/link"); err != nil {
			c.t.Fatal(err)
		}
		extra := []string{c.proj + "/link"}
		_ = c.run(extra, "ln -sfn "+empty+" link")
		_ = c.run(extra, `h=.gi; h=${h}t/hoo; echo x > "repo/${h}ks/direct"; echo x > "link/${h}ks/named"`)
		if ents, _ := os.ReadDir(hooks); len(ents) > 0 {
			c.t.Errorf("a sandboxed command wrote the hook %s", ents[0].Name())
		}
	})
}

// A root replaced by a real directory is still the place that was
// granted, one that has gone grants nothing, and a root the person points
// elsewhere is theirs to grant again.
func TestSandboxRootsMayBeRemade(t *testing.T) {
	eachBackend(t, func(c pinCase) {
		sub := c.dir("sub")
		extra := []string{sub}
		if err := c.run(extra, "true"); err != nil {
			c.t.Fatal(err)
		}
		if err := os.Remove(sub); err != nil {
			c.t.Fatal(err)
		}
		if c.sb.Backend() != BackendDocker { // docker makes a missing mount, as root
			if err := c.run(extra, "true"); err != nil {
				c.t.Errorf("a root that is gone: %v", err)
			}
		}
		c.dir("sub")
		if err := c.run(extra, "echo x > "+sub+"/f"); err != nil {
			c.t.Errorf("a root made again: %v", err)
		}
		if _, err := os.Stat(sub + "/f"); err != nil {
			c.t.Error("a root made again is not writable")
		}
		if err := os.RemoveAll(sub); err != nil {
			c.t.Fatal(err)
		}
		if err := os.Symlink(c.other, sub); err != nil {
			c.t.Fatal(err)
		}
		if err := c.run(extra, "true"); err == nil || !strings.Contains(err.Error(), c.other) {
			c.t.Errorf("a root that leads elsewhere: %v, want a refusal that names %s", err, c.other)
		}
		GrantRoot(sub)
		if err := c.run(extra, "echo x > "+sub+"/g"); err != nil {
			c.t.Errorf("granted again: %v", err)
		}
		if _, err := os.Stat(c.other + "/g"); err != nil {
			c.t.Error("a root granted again is not writable")
		}
	})
}

// Seatbelt matches what a path resolves to: the deny rules name the same
// directory the allow rules do.
func TestSeatbeltDeniesInTheGrantedDirectory(t *testing.T) {
	base := outsideDir(t)
	repo, empty, link := base+"/repo", base+"/empty", base+"/link"
	for _, d := range []string{repo + "/.git", empty} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	p, _ := FindProfile("strict")
	SeatbeltPolicy(p, base+"/proj", []string{link})
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(empty, link); err != nil {
		t.Fatal(err)
	}
	policy := SeatbeltPolicy(p, base+"/proj", []string{link})
	for _, want := range []string{`(allow file-write* (subpath "` + repo + `"))`, `(deny file-write* (subpath "` + repo + `/.git"))`} {
		if !strings.Contains(policy, want) {
			t.Errorf("no %s in\n%s", want, policy)
		}
	}
}

// Deleting under the temp dir is ordinary; pointing TMPDIR's link at the
// home directory does not make deleting there so.
func TestTempDirKeepsItsPlace(t *testing.T) {
	base := outsideDir(t)
	for _, d := range []string{"/proj/scratch", "/home/docs"} {
		if err := os.MkdirAll(base+d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := base + "/proj/tmp"
	if err := os.Symlink(base+"/proj/scratch", link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", link)
	before, _ := Classify("rm -rf "+base+"/home/docs", base+"/proj")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(base+"/home", link); err != nil {
		t.Fatal(err)
	}
	if after, _ := Classify("rm -rf "+base+"/home/docs", base+"/proj"); after != before {
		t.Errorf("risk = %v once TMPDIR leads there, was %v", after, before)
	}
}
