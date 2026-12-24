package shell

import "testing"

func TestHookSkip(t *testing.T) {
	for _, line := range []string{
		"git commit --no-verify -m x",
		"git commit -m x --no-veri",
		"git commit -n -m x",
		"git commit -nm x",
		"git commit -anm x",
		"git commit --no-verify",
		`git commit --no-"verify"`,
		"git push --no-verify origin main",
		"git merge --no-verify topic",
		"git pull --no-verify",
		"git rebase --no-verify main",
		"git am --no-verify p.patch",
		"git am -n p.patch",
		"git am -3n p.patch",
		"/usr/bin/git -C sub commit -n",
		"cd sub && git add . && git commit -n -m x",
		"sudo -u me git commit -n",
		"timeout 5 git push --no-verify",
		"sh -c 'git commit -n'",
		`eval "git commit -n"`,
		"echo $(git commit -n)",
		"if true; then git commit -n; fi",
		"case x in x) git commit -n;; esac",
		"find . -name x -exec git commit -n {} ;",
		"bash <<EOF\ngit commit -n\nEOF",
		"git rebase -x 'git commit --amend --no-verify' main",
		"git submodule foreach 'git commit -n'",
		"git -c core.hooksPath=/dev/null commit -m x",
		"git -c core.hookspath= push",
		"git --config-env=core.hooksPath=NOPE commit",
		"git config core.hooksPath /tmp/h",
		"git config --global core.hooksPath /tmp/h",
		"HUSKY=0 git commit -m x",
		"env HUSKY=0 git push",
		"export HUSKY=0 && git commit -m x",
		"HUSKY_SKIP_HOOKS=1 git merge topic",
		"SKIP=lint git commit -m x",
		"LEFTHOOK=0 git commit -m x",
		"GIT_CONFIG_PARAMETERS=\"'core.hooksPath'='/x'\" git commit",
		"GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=core.hooksPath GIT_CONFIG_VALUE_0=/x git commit",
		"GIT_CONFIG_GLOBAL=/x git commit",
	} {
		if HookSkip(line) == "" {
			t.Errorf("%q: not seen to skip hooks", line)
		}
	}
	for _, line := range []string{
		"git commit -m x",
		`git commit -m "drop --no-verify and -n"`,
		"git commit -m --no-verify",
		"git commit --message --no-verify",
		"git commit -mn",
		"git commit -am -n",
		"git commit -uno",
		"git commit -- -n",
		"git commit --no-verbose",
		"git commit --amend --no-edit",
		"git commit -F - <<'EOF'\ngit commit --no-verify\nEOF",
		"git push -n",
		"git push -o --no-verify",
		"git merge -n topic",
		"git am -C1 p.patch",
		"git rebase -n main",
		"git merge --no-verify-signatures topic",
		"git log -n 3",
		"git log --grep=--no-verify",
		`echo "git commit -n"`,
		"grep -rn 'git commit --no-verify' .",
		"ls # git commit -n",
		"git config core.hooksPath",
		"git config --get core.hooksPath",
		"git config --unset core.hooksPath",
		"git -c user.name=x commit -m y",
		"HUSKY=0 npm ci",
		"SKIP=1 go test ./...",
		"HUSKY=1 git commit -m x",
		"(HUSKY=0 npm ci) && git status",
	} {
		if why := HookSkip(line); why != "" {
			t.Errorf("%q: %q, want nothing", line, why)
		}
	}
}
