package shell

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// literalDenyPrefix returns the directory a deny glob names when the
// glob is a literal path with a "/**" tail — the only shape a backend
// can express as a mount or a subpath rule. It is relative to a write
// root; "" means the glob needs a wildcard match instead.
func literalDenyPrefix(glob string) string {
	if !strings.HasSuffix(glob, "/**") {
		return ""
	}
	head := strings.TrimSuffix(glob, "/**")
	if head == "" || strings.ContainsAny(head, "*?") {
		return ""
	}
	return head
}

// wildcardGlobs are the deny globs no mount or subpath rule can express.
func wildcardGlobs(globs []string) []string {
	var out []string
	for _, g := range globs {
		if literalDenyPrefix(g) == "" {
			out = append(out, g)
		}
	}
	return out
}

// docker builds the container that carries the profile: the write roots
// are bind-mounted read-write and everything else the command can see is
// read-only, deny globs with a literal prefix are re-mounted read-only on
// top, and a profile with no network gets --network=none.
func (s *Sandbox) docker(ctx context.Context, p Profile, root string, extra []string, denied []hiddenPath, command string) (*exec.Cmd, error) {
	bin, err := s.lookPath("docker")
	if err != nil {
		return nil, err
	}
	roots := p.WritableRoots(root, extra, os.TempDir())
	writable := map[string]bool{}
	for _, d := range roots {
		writable[d] = true
	}
	args := []string{"run", "--rm", "-i"}
	proxyURL := ""
	switch px := s.egressProxy(); {
	case p.Network && px != nil:
		// The egress policy: a network with no route out and no host on
		// it, where the sidecar forwarding to the proxy is the one way through.
		addr, err := s.dockerEgressSidecar(ctx, bin, px)
		if err != nil {
			return nil, fmt.Errorf("egress policy: %w", err)
		}
		proxyURL = "http://" + addr
		args = append(args, "--network", EgressNetwork)
	case p.Network:
		args = append(args, "--network", "bridge")
	default:
		args = append(args, "--network", "none")
	}
	if len(roots) == 0 {
		// Nothing is writable, the container's own filesystem included.
		args = append(args, "--read-only")
	}
	var mounted []string
	for _, d := range append([]string{root}, extra...) {
		d = filepath.Clean(d)
		real, exists, err := heldRoot(d)
		if err != nil {
			return nil, err
		}
		if _, err := os.Lstat(real); err == nil && !exists {
			continue // a link to nothing: docker would make what it names
		}
		mounted = append(mounted, d)
		mount := real + ":" + d
		if !writable[d] {
			mount += ":ro"
		}
		args = append(args, "-v", mount)
	}
	// Deny globs that name a directory are mounted read-only over the
	// read-write root they live in. A path that is not there yet is
	// skipped: docker would create it, owned by root, which is worse
	// than leaving it to the command analysis in Profile.CheckCommand.
	for _, g := range p.DenyGlobs {
		head := literalDenyPrefix(g)
		if head == "" {
			continue
		}
		for _, r := range roots {
			// Looked for where the root was granted, not where its name
			// leads now, and covered under both names it has inside.
			real := PinRoot(r)
			if !exists(filepath.Join(real, head)) {
				continue
			}
			names := []string{r}
			if real != r && slices.ContainsFunc(mounted, func(d string) bool { return within(d, real) }) {
				names = append(names, real)
			}
			for _, n := range names {
				args = append(args, "-v", filepath.Join(real, head)+":"+filepath.Join(n, head)+":ro")
			}
		}
	}
	if writable[filepath.Clean(os.TempDir())] {
		args = append(args, "--tmpfs", "/tmp")
	}
	// The mounts by the name they have inside; the rules' paths have no links.
	inside := func(p string) (names []string) {
		for _, d := range mounted {
			if real, err := filepath.EvalSymlinks(d); err == nil && within(real, p) {
				rel, _ := filepath.Rel(real, p)
				names = append(names, filepath.Join(d, rel))
			}
		}
		return names
	}
	var realRoots []string
	for _, r := range roots {
		if real, err := filepath.EvalSymlinks(r); err == nil {
			realRoots = append(realRoots, real)
		}
	}
	for _, d := range heldDirs(denied, realRoots, keptReadOnly(p.DenyGlobs, realRoots)) {
		for _, n := range inside(d) {
			args = append(args, "-v", d+":"+n)
		}
	}
	for _, h := range denied {
		file, dir, err := closedStandIns()
		if err != nil {
			return nil, fmt.Errorf("hiding what a deny rule names: %w", err)
		}
		if h.dir {
			file = dir
		}
		for _, n := range inside(h.path) {
			args = append(args, "-v", file+":"+n+":ro")
		}
	}
	args = append(args, "-w", root)
	if uid := sandboxUser(); uid != "" {
		args = append(args, "-u", uid)
	}
	if proxyURL != "" {
		for _, kv := range WithProxyEnv(nil, proxyURL) {
			args = append(args, "-e", kv)
		}
	}
	// Names only: docker reads the value from its own environment
	// (ScrubEnv, below), so it never shows in the process list.
	for _, n := range SessionSecretNames() {
		args = append(args, "-e", n)
	}
	args = append(args, s.Image(), "sh", "-c", command)
	cmd := exec.CommandContext(ctx, bin, args...)
	// The container process must not inherit the agent's credentials: a
	// model command inside the sandbox could echo $ANTHROPIC_API_KEY into
	// the writable workspace mount (the landlock and seatbelt backends
	// already scrub; docker did not).
	cmd.Env = ScrubEnv(os.Environ())
	SetProcessGroup(cmd)
	return cmd, nil
}

// within reports whether p is dir or beneath it.
func within(dir, p string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}

func sandboxUser() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	uid, gid := os.Getuid(), os.Getgid()
	if uid < 0 || gid < 0 {
		return ""
	}
	return fmt.Sprintf("%d:%d", uid, gid)
}
