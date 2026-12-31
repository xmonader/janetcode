package shell

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// SeatbeltPolicy is the sandbox-exec profile text for one janetcode
// profile: reads stay broad, the write roots are allowed by subpath, the
// deny globs are denied after them (a later rule wins in seatbelt), and
// a profile with no network denies network*.
//
// It is exported so a test can state the policy per profile, and so
// /sandbox could one day show it.
func SeatbeltPolicy(p Profile, root string, extra []string) string {
	return seatbeltPolicy(p, root, extra, nil, 0)
}

// seatbeltPolicy is SeatbeltPolicy with the egress proxy's port: when
// it is set and the profile has a network, network access is narrowed to
// connecting to the proxy on localhost, plus listening on localhost so a
// dev server still works.
func seatbeltPolicy(p Profile, root string, extra []string, denied []hiddenPath, proxyPort int) string {
	var b strings.Builder
	b.WriteString("(version 1)\n(deny default)\n(allow file-read*)\n")
	roots := p.WritableRoots(root, extra, os.TempDir())
	for _, r := range roots {
		for _, rr := range seatbeltPaths(r) {
			b.WriteString(`(allow file-write* (subpath ` + sbString(rr) + `))` + "\n")
		}
	}
	if len(roots) > 0 {
		// The macOS temp dir is reached through three names.
		if isTempRoot(roots) {
			b.WriteString(`(allow file-write* (subpath "/tmp") (subpath "/private/tmp") (subpath "/var/tmp"))` + "\n")
		}
	}
	for _, g := range p.DenyGlobs {
		if head := literalDenyPrefix(g); head != "" {
			for _, r := range roots {
				// The names the root was allowed under above. Seatbelt
				// matches the resolved path of what a command opens, so a
				// deny on the unresolved name alone never fires: with the
				// project under /tmp (a link to /private/tmp), strict's deny
				// on /tmp/proj/.git left git history writable.
				for _, rr := range seatbeltPaths(r) {
					b.WriteString(`(deny file-write* (subpath ` + sbString(filepath.Join(rr, head)) + `))` + "\n")
				}
			}
			continue
		}
		if re := seatbeltDenyRegex(g); re != "" {
			b.WriteString(`(deny file-write* (regex #"` + re + `"))` + "\n")
		}
	}
	b.WriteString(seatbeltHidden(withDenied(hiddenPaths(append([]string{root}, roots...)), denied)))
	for _, h := range denied {
		for _, d := range h.held { // renaming it would take the file from its place
			b.WriteString("(deny file-write-unlink (literal " + sbString(d) + "))\n")
		}
	}
	b.WriteString(`(allow file-ioctl (regex #"^/dev/"))
(allow file-write-data (regex #"^/dev/"))
(allow process-exec*)
(allow process-fork)
(allow signal)
(allow sysctl-read)
`)
	b.WriteString(seatbeltMach(p.Network, os.Getenv("JANETCODE_SANDBOX_MACH")))
	if p.Network && proxyPort > 0 {
		fmt.Fprintf(&b, "(deny network*)\n(allow network-outbound (remote tcp \"localhost:%d\"))\n(allow network-bind (local ip \"localhost:*\"))\n(allow network-inbound (local ip \"localhost:*\"))\n", proxyPort)
	} else if p.Network {
		b.WriteString("(allow network*)\n")
	} else {
		b.WriteString("(deny network*)\n")
	}
	b.WriteString("(allow ipc-posix-shm)\n")
	return b.String()
}

// seatbeltPaths are the names a rule for a write root has to carry: the
// root as given and, when it differs, the directory it was granted as.
func seatbeltPaths(root string) []string {
	if real := PinRoot(root); real != root {
		return []string{root, real}
	}
	return []string{root}
}

// sbString quotes a path as a seatbelt string literal. A directory name
// holding a double quote otherwise ends the string early and the rest of
// the name is read as policy.
func sbString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// isTempRoot reports whether the temp dir is among the write roots.
func isTempRoot(roots []string) bool {
	tmp := filepath.Clean(os.TempDir())
	for _, r := range roots {
		if r == tmp {
			return true
		}
	}
	return false
}

// seatbeltDenyRegex turns a "**/"-anchored deny glob into the regex
// seatbelt matches absolute paths with. "**/id_rsa" becomes "/id_rsa$",
// "**/.ssh/**" becomes "/\.ssh/". A glob of any other shape returns "",
// and Profile.CheckCommand is what refuses it.
func seatbeltDenyRegex(glob string) string {
	if !strings.HasPrefix(glob, "**/") {
		return ""
	}
	tail := strings.TrimPrefix(glob, "**/")
	dir := false
	if strings.HasSuffix(tail, "/**") {
		tail, dir = strings.TrimSuffix(tail, "/**"), true
	}
	if strings.ContainsAny(tail, "*?") {
		return ""
	}
	out := "/" + regexEscape(tail)
	if dir {
		return out + "/"
	}
	return out + "$"
}

// regexEscape quotes the characters a path may carry that mean
// something in seatbelt's regex syntax.
func regexEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune(`.+*?()|[]{}^$\`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (s *Sandbox) seatbelt(ctx context.Context, p Profile, root string, extra []string, denied []hiddenPath, command string) (*exec.Cmd, error) {
	bin, err := s.lookPath("sandbox-exec")
	if err != nil {
		return nil, err
	}
	port := s.proxyPort(p)
	cmd := exec.CommandContext(ctx, bin, "-p", seatbeltPolicy(p, root, extra, denied, port), "sh", "-c", command)
	cmd.Dir = root
	cmd.Env = ScrubEnv(os.Environ())
	if port > 0 {
		cmd.Env = WithProxyEnv(cmd.Env, fmt.Sprintf("http://localhost:%d", port))
	}
	SetProcessGroup(cmd)
	return cmd, nil
}
