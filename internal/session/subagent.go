package session

import "path/filepath"

// A subagent that has not finished keeps its conversation in
// <id>.sub-<task>.json beside the session file, so it can be continued
// after a restart (package agent). The name matches the glob Delete uses
// for sidecars, and a fork, which has another file name, starts with none.

// SubagentPath is where the subagent task of the session at sessionPath
// is saved.
func SubagentPath(sessionPath, task string) string {
	return sidecar(sessionPath, ".sub-"+task+".json")
}

// SubagentPaths lists the saved subagents of the session at sessionPath.
func SubagentPaths(sessionPath string) []string {
	files, _ := filepath.Glob(SubagentPath(sessionPath, "*"))
	return files
}
