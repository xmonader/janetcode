// Package ownrepo, imported for its effect by every test package that runs
// git, makes git find the repository from the directory it runs in.
//
// `git rebase --exec` and git hooks run their commands with GIT_DIR set.
// Tests started that way ran their `git init`, `git config` and `git commit`
// for a temp repo against the repository being rebased: it was left marked
// bare, with junk branches and another user's name.
package ownrepo

import (
	"os"
	"strings"
)

func init() {
	for _, kv := range os.Environ() {
		// What `git rev-parse --local-env-vars` lists.
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_PREFIX",
			"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE",
			"GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE", "GIT_SHALLOW_FILE", "GIT_NO_REPLACE_OBJECTS",
			"GIT_REPLACE_REF_BASE", "GIT_INTERNAL_SUPER_PREFIX", "GIT_CONFIG", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT",
			// Rebase also hands on who the commit is by.
			"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_AUTHOR_DATE", "GIT_REFLOG_ACTION", "GIT_EXEC_PATH":
			os.Unsetenv(name)
		}
	}
}
