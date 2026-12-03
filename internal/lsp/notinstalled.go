package lsp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// notInstalledError is a language server whose binary is not on PATH. It
// is a type of its own so the per-edit diagnostics note can be told apart
// from a server that started and then failed.
type notInstalledError struct{ command string }

func (e *notInstalledError) Error() string { return e.command + " is not installed" }

// IsNotInstalled reports whether err says a language server's binary is
// missing.
func IsNotInstalled(err error) bool {
	var n *notInstalledError
	return errors.As(err, &n)
}

// NoticeOnce records that the "server is not installed" note has been
// shown for this server in this project and reports whether this call is
// the first to do so. A missing server is true in every session until the
// user installs it, so repeating the note each time only teaches everyone
// to skip it; /lsp and the doctor still report the state on demand.
// dir is a state directory the marker may be written under. When the
// marker cannot be written the note is shown, since losing it is worse
// than repeating it.
func NoticeOnce(dir, root, server string) bool {
	sum := sha256.Sum256([]byte(root + "\x00" + server))
	marker := filepath.Join(dir, "lsp-notices", hex.EncodeToString(sum[:16]))
	if _, err := os.Stat(marker); err == nil {
		return false
	}
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
		return true
	}
	body := fmt.Sprintf("%s: %s\n", root, server)
	if err := os.WriteFile(marker, []byte(body), 0o600); err != nil {
		return true
	}
	return true
}
