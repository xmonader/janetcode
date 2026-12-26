package team

import (
	"strings"
	"testing"
)

func TestAskedTellsARequestForATeamFromTalk(t *testing.T) {
	saved := []string{"review", "ship-it"}
	for _, s := range []string{
		"set a team of agents to work on this",
		"Set up a team of three agents to fix the crash in the parser.",
		"I want a team for this. bo fixes the code and keeps the diff small.",
		"use a team of reviewers on the last commit",
		"spin up an agent team for the migration",
		"put together a team to fix this",
		"team: ada writes the fix, rex reviews it, tess tests",
		"ada writes the parser, rex reviews it and sends it back if something is wrong.",
		"Bo fixes the bug. Rex reviews bo's work for edge cases. Then tess writes tests and runs them.",
		"have ada implement the endpoint and rex review it",
		"fix it: sam codes it, kim checks it and sends it back to sam",
		"maya coordinates. bo can edit and fixes the code.",
		"let maya coordinate",
		"maya is the coordinator; bo writes the code",
		"with uma as coordinator, have bo fix the tests",
		"have one agent write the code and another review it",
		"use one agent to read the logs and another to check the config",
		"one agent writes the migration, another reviews it",
		"agent x for the frontend, agent y for the backend: agent x should build the form and agent y will add the route",
		"I need an agent for the docs and a second agent for the tests",
		"ada should write the change and rex should audit it",
		"run the review team on the empty-list crash",
		"use my saved team ship-it for this",
		"please fix this with the review team",
		"get a team of 3 to do it",
		"I want ada to write the migration and rex to review it",
		"i want ada on glm 5.3 flash writing the code and bob on kimi k3 reviewing",
		"use two agents, one to implement and one to review",
		"create a team with a coordinator, a builder and a reviewer to add dark mode",
		"have sam implement the endpoint, then hand off to lee for review",
		"spawn a builder and a reviewer agent and let them iterate until it's right",
		"ask a coordinator agent to split this between three workers",
		"team up a frontend and a backend agent to build the settings page",
	} {
		if _, _, ok := Asked(s, saved); !ok {
			t.Errorf("missed: %q", s)
		}
	}
	for _, s := range []string{
		"add a Team model",
		"the team page is broken",
		"our team uses tabs",
		"fix the coordinator class",
		"assign the reviewer field",
		"use explore to find where sessions are saved",
		"ask a subagent to review this file",
		"use the task tool to search for callers",
		"review this file",
		"write a test for parse_duration and run it",
		"fix the bug and then run the tests",
		"the team lead reviews every PR before merge",
		"we have a team of five engineers working on the billing service",
		"create a team table with a name and an owner column",
		"add a coordinator to the saga so that compensation runs in order",
		"the scheduler coordinates the workers and the worker writes the result",
		"Kubernetes coordinates containers",
		"go builds the binary and ci runs the tests",
		"webpack builds the bundle, jest runs the tests and eslint checks the style",
		"the parser reads the file, the writer writes it back",
		"rex reviews all our pull requests",
		"how do I set up a team of agents?",
		"what does the review team do",
		"why does one agent crash when another starts?",
		"rename the string \"a team of agents\" in the help text",
		"change `ada writes, rex reviews` in the example",
		"it fixes the race but it breaks the test",
		"this reviews the input and that writes it",
		"add a team: field to the yaml",
		"team: platform",
		"the reviewer field is assigned when a user writes a comment",
		"run the reviews again",
		"update the team settings page to use a two column layout",
		"when the server writes the log, the client reads it",
		"have the tests run before the build",
		"let me know what you think, and write it down",
		"the agent writes a plan and the user reviews it",
		"our coordinator role is called admin in the database",
	} {
		if name, _, ok := Asked(s, saved); ok {
			t.Errorf("took for a request (%q): %q", name, s)
		}
	}
}

func TestAskedNamesThePeopleGivenJobs(t *testing.T) {
	for in, want := range map[string]string{
		"bo fixes the login crash. rex reviews it.":     "bo rex",
		"Maya coordinates, bo fixes login, rex reviews": "maya bo rex",
		"set a team of agents to work on this":          "",
		"have ada write the endpoint and rex review it": "ada rex",
	} {
		if _, people, ok := Asked(in, nil); !ok || strings.Join(people, " ") != want {
			t.Errorf("%q: %v, %v", in, people, ok)
		}
	}
}
