package team

import (
	"regexp"
	"slices"
	"strings"
)

// Asked reports whether the user's own words may ask for a team of agents,
// and which saved one they name, if any. Patterns cannot tell a request
// from talk about a program that has teams or agents in it, so this leans
// to yes and the note it leads to leaves the judgement to the model.
//
// The caller passes what the user wrote themselves, without what they
// quote or paste.
//
// Members named with jobs of their own are returned as people: a request
// that never says "team" or "agent", which a model is quick to overlook.
func Asked(words string, saved []string) (name string, people []string, asked bool) {
	text := strings.ToLower(quotedSpans.ReplaceAllString(words, " x "))
	for _, n := range saved {
		if savedAsk(strings.ToLower(n)).MatchString(text) {
			return n, nil, true
		}
	}
	var sentences []string
	for _, s := range sentenceEnd.Split(text, -1) {
		if s = strings.TrimSpace(s); s != "" && !asking.MatchString(s) {
			sentences = append(sentences, s)
		}
	}
	// Named agents with jobs, which may be a sentence each.
	jobs, strong := map[string]bool{}, false
	coordinator := false
	add := func(who string) {
		if !slices.Contains(people, who) {
			people = append(people, who)
		}
	}
	for _, s := range sentences {
		having := false
		for _, part := range clauseEnd.Split(s, -1) {
			part = strings.TrimSpace(part)
			if m := coordinates.FindStringSubmatch(part); m != nil && personName(m[1]) {
				add(m[1])
				coordinator = true
			}
			if m := asCoordinator.FindStringSubmatch(part); m != nil && personName(m[1]) {
				add(m[1])
				coordinator = true
			}
			m := jobClause.FindStringSubmatch(part)
			if m == nil {
				if m = haveClause.FindStringSubmatch(part); m != nil {
					having = true
				} else if having {
					// "have ada write it and rex review it"
					m = bareClause.FindStringSubmatch(part)
				}
			}
			if m != nil && personName(m[1]) {
				jobs[m[1]] = true
				add(m[1])
				strong = strong || strongVerb.MatchString(m[2])
			}
		}
	}
	if len(jobs) >= 2 && strong || coordinator && len(jobs) >= 1 {
		return "", people, true
	}
	if hints.MatchString(teamThings.ReplaceAllString(strings.Join(sentences, ". "), "x")) {
		return "", nil, true
	}
	for _, s := range sentences {
		for _, re := range teamAsks {
			if re.MatchString(s) {
				return "", nil, true
			}
		}
	}
	return "", nil, coordinator && len(people) > 0
}

const (
	count     = `(?:two|three|four|five|six|seven|eight|[2-8])`
	askVerb   = `(?:set|sets|setup|spin|put|start|run|use|create|make|assemble|launch|want|need|get|have|let|with|deploy)`
	agentNoun = `(?:ai )?(?:agents|subagents|sub-agents|reviewers|workers|bots|models)`
	// jobs a member is given, as "ada writes" and as "have ada write".
	strongJobs = `write|review|fix|implement|code|refactor|audit|draft|critique|verify`
	otherJobs  = `test|check|document|plan|research|investigate|design|build|run|explore|translate|summari[sz]e`
)

// A role an agent is given, and a job as "ada to write", "ada writing".
const (
	roleNoun = `(?:builder|reviewer|tester|coder|critic|planner|architect|researcher|coordinator|implementer|auditor)`
	jobForm  = `(?:to (?:` + strongJobs + `|` + otherJobs + `)|(?:writing|reviewing|fixing|implementing|coding|testing|checking|planning|researching|coordinating))`
)

var (
	hints = regexp.MustCompile(`\b(?:sub-?)?agents\b` +
		`|\b` + askVerb + `\b[^.]{0,40}\bteam\b|\bteam up\b` +
		`|\bcoordinator agent\b` +
		`|\b` + roleNoun + `\b.{0,60}\b(?:and|then|,) (?:an? |the )?(?:\w+ )?` + roleNoun + `\b` +
		`|\bhands? (?:it )?(?:off|over) to \w+ (?:for|to)\b` +
		`|\b(?:want|have|get|let|ask|need|use)\b.{1,60}\b` + jobForm + `\b.*\band (?:\w+ ){1,8}?` + jobForm + `\b`)

	// teamThings are parts of a program named after a team, or a team of
	// people: no hint of agents.
	teamThings = regexp.MustCompile(`\bteams?(?:'s)? (?:page|table|model|endpoint|settings|management|screen|field|members?|record|row|view|form|api|lead|name|id|list|column|class)s?\b` +
		`|\bteam of (?:\w+ )?(?:engineers|people|developers|users|players|the)\b`)

	quotedSpans = regexp.MustCompile("`[^`\n]*`|\"[^\"\n]*\"|“[^”\n]*”")
	sentenceEnd = regexp.MustCompile(`[.!?]+(?:\s|$)|\n+`)
	// A question about teams is not a request for one.
	asking    = regexp.MustCompile(`^(?:how|what|why|where|when|who|which|does|do|is|are|did|explain|describe)\b`)
	clauseEnd = regexp.MustCompile(`[,;:]| and | then | while |->|→`)

	teamAsks = []*regexp.Regexp{
		regexp.MustCompile(`\b` + askVerb + `\b[^.]{0,30}\ba(?:n)? (?:small )?team of (?:` + count + ` )?` + agentNoun + `\b`),
		regexp.MustCompile(`\b` + askVerb + `\b[^.]{0,30}\ba team of ` + count + `(?:\s*[:,(]| to\b| for\b| on\b|$)`),
		regexp.MustCompile(`\b(?:set|sets|setup|spin|put|assemble|want|need|use|start|launch|get)\b(?: up| together| me)? an? (?:small )?(?:agent )?team (?:for|to|on) (?:this|that|it|the|fix|build|review|do|work)\b`),
		regexp.MustCompile(`\b(?:set up|spin up|put together|assemble|use|start|launch|create) an? (?:agent team|team of agents)\b`),
		regexp.MustCompile(`^(?:please )?team\s*:\s*\S+(?:\s+\S+){3,}`),
		regexp.MustCompile(`\b(?:have|use|get|let|want|need|ask|assign)\b[^.]{0,30}\bone (?:sub-?)?agent\b.*\b(?:another|a second|the other)\b`),
		regexp.MustCompile(`^one (?:sub-?)?agent (?:to |should |will )?\w+.*\b(?:another|a second|the other)\b`),
		regexp.MustCompile(`\bagent \w+ (?:for|to|should|will)\b.*\bagent \w+ (?:for|to|should|will)\b`),
		regexp.MustCompile(`\b(?:an|one) agent (?:for|to) \w+.*\b(?:another|a second)(?: agent)? (?:for|to) \w+`),
	}

	coordinates   = regexp.MustCompile(`^(?:(?:please|with|let|have) )?(\w+)(?: should| will)? (?:coordinates?|coordinating)(?: (?:them|it|the (?:team|others|agents|work))\b.*)?$`)
	asCoordinator = regexp.MustCompile(`\b(\w+) (?:as|is) (?:the |a |their )?coordinator\b`)

	jobClause  = regexp.MustCompile(`^(?:(?:and|then|also|after that) )?(?:agent )?(\w+) ((?:(?:should|will) (?:` + strongJobs + `|` + otherJobs + `))|(?:` + strongJobs + `|` + otherJobs + `)(?:es|s))\b`)
	haveClause = regexp.MustCompile(`^(?:(?:and|then|also|please) )?(?:(?:have|let) )(?:agent )?(\w+) (` + strongJobs + `|` + otherJobs + `)\b`)
	bareClause = regexp.MustCompile(`^(?:(?:and|then) )?(\w+) (` + strongJobs + `|` + otherJobs + `)\b`)
	strongVerb = regexp.MustCompile(`^(?:(?:should|will) )?(?:` + strongJobs + `)`)
)

// notNames are words that stand where an agent's name would and are not
// one: pronouns and determiners, the parts of a program, and the tools
// whose doings are ordinary talk about a build.
var notNames = strings.Fields(`i we you he she it they this that these those there the a an each every one all any some no nobody somebody someone anyone everyone who which what and or but so then also now here please just only still never always not if when while because after before both either neither other another same new old my our your his her their its
ci cd go git make npm yarn pnpm node deno bun python pytest jest vitest mocha cargo rust gradle maven mvn webpack vite rollup babel tsc eslint prettier ruff black mypy gcc clang cmake bazel docker compose kubernetes terraform ansible nginx redis postgres mysql sqlite kafka github gitlab jenkins
code test tests build builds server client app api ui cli function method class struct module package file files script scripts job jobs task tasks step steps pipeline workflow hook hooks service daemon worker thread process program tool system user users admin team agent agents model models parser lexer compiler linter formatter handler controller manager scheduler router reader writer loader builder runner reviewer tester coordinator editor checker validator config option flag field line commit branch pr patch diff doc docs readme page button form query request response data database db cache queue log logs error errors bug bugs main master release version second first next last nothing everything something anything`)

func personName(w string) bool {
	return len(w) > 1 && len(w) <= 24 && !strings.ContainsAny(w, "_0123456789") && !slices.Contains(notNames, w)
}

func savedAsk(name string) *regexp.Regexp {
	n := regexp.QuoteMeta(name)
	return regexp.MustCompile(`\b(?:run|use|start|launch|with|ask|get|put|give|have|let)\b[^.]{0,25}(?:\b(?:the |my |our )?` + n + ` team\b|\b(?:the |my )?(?:saved )?team (?:called |named )?` + n + `\b)`)
}
