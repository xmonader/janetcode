//go:build linux

package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The Landlock backend needs its rules applied between fork and exec,
// and os/exec has no hook there. So the sandboxed command is started as
// this same binary, re-executed with landlockSentinel as its first
// argument and the policy in landlockEnv: the init below runs before
// main, locks itself into the Landlock domain, and execs the real
// command, which inherits the domain. Every binary that imports this
// package carries the hook, so it works in the test binary too.
const (
	landlockSentinel = "__janetcode_landlock_exec__"
	landlockEnv      = "JANETCODE_LANDLOCK_POLICY"
)

// landlockSpec is the policy handed to the re-executed process.
type landlockSpec struct {
	// Write are the directories that stay writable.
	Write []string `json:"write"`
	// Net reports whether the command may use the network. Taking it
	// away needs ABI 4; the caller has already refused otherwise.
	Net bool `json:"net"`
	// ProxyPort, with Net, narrows the network to TCP connects to this
	// one port (the egress proxy on loopback) and takes every other
	// socket away, so the proxy is the only way out. Needs ABI 4.
	ProxyPort int `json:"proxy_port,omitempty"`
}

// landlockRuleNetPort is LANDLOCK_RULE_NET_PORT (ABI 4), which x/sys
// does not name yet.
const landlockRuleNetPort = 2

// netPort mirrors struct landlock_net_port_attr.
type netPort struct {
	access uint64
	port   uint64
}

// Landlock's ABI 1 write accesses. Read and execute are deliberately not
// handled: a profile's reads are broad, and a ruleset that does not
// handle an access does not restrict it.
const landlockFSWrite = unix.LANDLOCK_ACCESS_FS_WRITE_FILE |
	unix.LANDLOCK_ACCESS_FS_REMOVE_DIR |
	unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
	unix.LANDLOCK_ACCESS_FS_MAKE_CHAR |
	unix.LANDLOCK_ACCESS_FS_MAKE_DIR |
	unix.LANDLOCK_ACCESS_FS_MAKE_REG |
	unix.LANDLOCK_ACCESS_FS_MAKE_SOCK |
	unix.LANDLOCK_ACCESS_FS_MAKE_FIFO |
	unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
	unix.LANDLOCK_ACCESS_FS_MAKE_SYM

// landlockABI reports the kernel's Landlock ABI version, 0 for a kernel
// without it.
func landlockABI() int {
	r, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		return 0
	}
	return int(r)
}

// handledAccess is the access mask a ruleset governs at this ABI, and
// the mask granted on each write root.
func handledAccess(abi int) uint64 {
	access := uint64(landlockFSWrite)
	if abi >= 2 {
		// Without REFER handled, renaming or linking across directories
		// is denied outright — including between two directories the
		// profile makes writable.
		access |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if abi >= 3 {
		access |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	return access
}

// rulesetAttr is what the ruleset handles at this ABI. With no network,
// TCP connect and bind are handled (ABI 4), and from ABI 6 the command is
// also scoped out of abstract unix sockets created outside its domain.
// From ABI 6 every profile is scoped for signals, so a sandboxed command
// can signal its own children but not janetcode or the person's other
// programs.
//
// With an egress proxy (proxy), TCP connect is handled even though the
// profile has a network: the one rule added for the proxy's port is then
// the only connect allowed. Bind stays unhandled, so a dev server can
// still listen.
func rulesetAttr(abi int, net, proxy bool) unix.LandlockRulesetAttr {
	attr := unix.LandlockRulesetAttr{Handled_access_fs: handledAccess(abi)}
	if !net && abi >= 4 {
		attr.Handled_access_net = unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP
	}
	if net && proxy && abi >= 4 {
		attr.Handled_access_net = unix.LANDLOCK_ACCESS_NET_CONNECT_TCP
	}
	if abi >= 6 {
		attr.Scoped = unix.LANDLOCK_SCOPE_SIGNAL
		if !net {
			attr.Scoped |= unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET
		}
	}
	return attr
}

// landlockDevices stay writable under every profile. They are not the
// user's data: a shell that cannot write /dev/null fails at "> /dev/null",
// and one that cannot write its own terminal or /dev/fd cannot report
// anything at all. Nothing here is a path a command could keep.
var landlockDevices = []string{
	"/dev/null", "/dev/zero", "/dev/full", "/dev/random", "/dev/urandom",
	"/dev/tty", "/dev/ptmx", "/dev/pts", "/dev/shm", "/dev/fd", "/proc/self/fd",
}

func init() {
	if len(os.Args) < 3 || os.Args[1] != landlockSentinel {
		return
	}
	// This process exists only to become the sandboxed command.
	runtime.LockOSThread()
	spec := landlockSpec{}
	if raw := os.Getenv(landlockEnv); raw != "" {
		if err := json.Unmarshal([]byte(raw), &spec); err != nil {
			landlockDie(fmt.Errorf("unreadable policy: %w", err))
		}
	}
	if err := applyLandlock(spec); err != nil {
		landlockDie(err)
	}
	_ = os.Unsetenv(landlockEnv)
	argv := os.Args[2:]
	if err := syscall.Exec(argv[0], argv, os.Environ()); err != nil {
		landlockDie(fmt.Errorf("exec %s: %w", argv[0], err))
	}
}

func landlockDie(err error) {
	fmt.Fprintln(os.Stderr, "sandbox (landlock): "+err.Error())
	os.Exit(126)
}

// applyLandlock puts the calling thread in a Landlock domain that lets
// writes happen only beneath spec.Write, and — from ABI 4 — takes TCP
// away when the profile has no network. execve inherits the domain, so
// the command started next is inside it.
func applyLandlock(spec landlockSpec) error {
	abi := landlockABI()
	if abi < 1 {
		return fmt.Errorf("this kernel has no Landlock")
	}
	proxy := spec.Net && spec.ProxyPort > 0
	attr := rulesetAttr(abi, spec.Net, proxy)
	if (!spec.Net || proxy) && abi < 4 {
		return fmt.Errorf("this kernel's Landlock ABI is %d, which cannot take the network away (needs ABI 4)", abi)
	}
	fd, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET,
		uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0)
	if errno != 0 {
		return fmt.Errorf("landlock_create_ruleset: %w", errno)
	}
	defer unix.Close(int(fd))
	for _, dir := range spec.Write {
		if err := landlockAllow(int(fd), dir, handledAccess(abi), openUnlinked); err != nil {
			return err
		}
	}
	for _, dev := range landlockDevices {
		if err := landlockAllow(int(fd), dev, handledAccess(abi), openPath); err != nil {
			return err
		}
	}
	if proxy {
		rule := netPort{access: unix.LANDLOCK_ACCESS_NET_CONNECT_TCP, port: uint64(spec.ProxyPort)}
		if _, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE,
			fd, landlockRuleNetPort, uintptr(unsafe.Pointer(&rule)), 0, 0, 0); errno != 0 {
			return fmt.Errorf("landlock_add_rule port %d: %w", spec.ProxyPort, errno)
		}
	}
	// Landlock refuses to restrict a thread that could still gain
	// privileges through a setuid binary.
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("prctl(no_new_privs): %w", err)
	}
	if !spec.Net || proxy {
		// Landlock's network rules are TCP only; the filter takes the
		// rest (see sandbox_seccomp_linux.go). Behind the egress proxy
		// that is what stops UDP (DNS included: the proxy resolves
		// names) and unix sockets reaching around it.
		if err := applyNoNetSeccomp(); err != nil {
			return err
		}
	}
	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, fd, 0, 0); errno != 0 {
		return fmt.Errorf("landlock_restrict_self: %w", errno)
	}
	return nil
}

// pathBeneath mirrors the kernel's packed struct landlock_path_beneath_attr.
// The kernel reads the first 12 bytes
// of what the pointer names, so the padding Go adds for alignment is
// never looked at.
type pathBeneath struct {
	access uint64
	fd     int32
	_      [4]byte
}

func openPath(p string) (*os.File, error) { return os.OpenFile(p, unix.O_PATH|unix.O_CLOEXEC, 0) }

// openUnlinked opens a write root by its real path, and fails when there
// is a link on the way: one that a command still running put there since
// the root was checked.
func openUnlinked(p string) (*os.File, error) {
	fd, err := unix.Openat2(unix.AT_FDCWD, p, &unix.OpenHow{Flags: unix.O_PATH | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS})
	if err == unix.ENOSYS || err == unix.EPERM { // a container's filter may not know it
		return openPath(p)
	}
	if err != nil {
		return nil, &os.PathError{Op: "openat2", Path: p, Err: err}
	}
	return os.NewFile(uintptr(fd), p), nil
}

func landlockAllow(ruleset int, dir string, access uint64, open func(string) (*os.File, error)) error {
	f, err := open(dir)
	if err != nil {
		// A write root that is not there (an extra dir that was removed)
		// is not a reason to run unsandboxed, or to fail: it simply
		// grants nothing.
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("open %s: %w", dir, err)
	}
	defer f.Close()
	// The kernel refuses a rule that grants a directory-only access on a
	// file, so a device node or a regular file keeps only the two
	// accesses that can apply to it.
	if fi, err := f.Stat(); err == nil && !fi.IsDir() {
		access &= unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_TRUNCATE
		if access == 0 {
			return nil
		}
	}
	rule := pathBeneath{access: access, fd: int32(f.Fd())}
	_, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE,
		uintptr(ruleset), unix.LANDLOCK_RULE_PATH_BENEATH,
		uintptr(unsafe.Pointer(&rule)), 0, 0, 0)
	if errno != 0 {
		return fmt.Errorf("landlock_add_rule %s: %w", dir, errno)
	}
	return nil
}

// landlock builds the command as a re-exec of this binary carrying the
// profile's policy (see the comment on landlockSentinel).
func (s *Sandbox) landlock(ctx context.Context, p Profile, root string, extra []string, command string) (*exec.Cmd, error) {
	abi := s.landlockABI()
	if abi < 1 {
		return nil, fmt.Errorf("this kernel has no Landlock (needs Linux 5.13 or newer with the LSM enabled)")
	}
	if !p.Network && abi < 4 {
		return nil, fmt.Errorf("the %s profile needs the network taken away, and Landlock ABI %d cannot do that (needs ABI 4, Linux 6.7)", p.Name, abi)
	}
	self, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("landlock: cannot re-execute this binary: %w", err)
	}
	sh := Default()
	argv := append([]string{landlockSentinel, sh.Path}, sh.Args...)
	argv = append(argv, command)
	roots, err := heldRoots(p.WritableRoots(root, extra, os.TempDir()))
	if err != nil {
		return nil, err
	}
	spec := landlockSpec{Write: roots, Net: p.Network}
	env := ScrubEnv(os.Environ())
	if port := s.proxyPort(p); port > 0 {
		if abi < 4 {
			return nil, fmt.Errorf("the egress policy needs bash's network narrowed to the egress proxy, and Landlock ABI %d cannot do that (needs ABI 4, Linux 6.7); install docker, use the strict profile, or set egress.default to allow", abi)
		}
		spec.ProxyPort = port
		env = WithProxyEnv(env, fmt.Sprintf("http://127.0.0.1:%d", port))
	}
	policy, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, self, argv...)
	cmd.Dir = root
	cmd.Env = append(env, landlockEnv+"="+string(policy))
	SetProcessGroup(cmd)
	return cmd, nil
}
