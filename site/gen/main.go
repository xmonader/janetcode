// Command gen writes the site's pages from the fragments in pages/, so the
// header, sidebar, footer and previous/next links are written once. The
// output is committed: the site is viewed as files, with no build step, and
// TestPagesAreUpToDate fails when the two disagree.
//
//	go run ./site/gen
package main

import (
	"embed"
	"fmt"
	"html"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/xmonader/janetcode/internal/slash"
)

//go:embed pages
var sources embed.FS

const repo = "https://github.com/xmonader/janetcode"

// base is where Pages serves the site. Only 404.html uses it: that page is
// served for any missing path, at any depth, so it cannot link relatively.
const base = "/janetcode/"

type entry struct {
	path string // the page's path under site/
	nav  string // its name in the sidebar
}

type section struct {
	name     string // the header's link text
	numbered bool   // the pages are steps, in order
	pages    []entry
}

var sections = []section{
	{name: "Guide", numbered: true, pages: []entry{
		{"guide/index.html", "Overview"},
		{"guide/install.html", "Install"},
		{"guide/connect.html", "Connect a model"},
		{"guide/first-task.html", "First task"},
		{"guide/review-undo.html", "Review and undo"},
		{"guide/permissions.html", "Permissions and safety"},
		{"guide/context.html", "Give it context"},
		{"guide/long-work.html", "Long work"},
		{"guide/models.html", "Subagents and models"},
		{"guide/automation.html", "Automation"},
	}},
	{name: "Features", pages: []entry{
		{"features/index.html", "Overview"},
		{"features/safety.html", "Safety"},
		{"features/undo.html", "Undo and history"},
		{"features/verification.html", "Verification"},
		{"features/context.html", "Context and memory"},
		{"features/sessions.html", "Sessions and jobs"},
		{"features/delegation.html", "Subagents"},
		{"features/extending.html", "Extending"},
		{"features/interfaces.html", "Interfaces"},
	}},
	{name: "Reference", pages: []entry{
		{"reference/index.html", "Overview"},
		{"reference/commands.html", "Commands and keys"},
		{"reference/flags.html", "Flags and exit codes"},
		{"reference/configuration.html", "Configuration"},
		{"reference/environment.html", "Environment"},
		{"reference/files.html", "Files and tools"},
	}},
	{name: "How it works", pages: []entry{{"how-it-works.html", "How it works"}}},
	{name: "Help", pages: []entry{{"help.html", "Help"}}},
}

// standalone are the pages outside every section.
var standalone = []string{"index.html", "404.html"}

type page struct {
	title, desc, body string
}

func load(name string) (page, error) {
	raw, err := sources.ReadFile(path.Join("pages", name))
	if err != nil {
		return page{}, err
	}
	head, body, ok := strings.Cut(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n---\n")
	if !ok {
		return page{}, fmt.Errorf("%s: no --- after the header", name)
	}
	p := page{body: body}
	for _, line := range strings.Split(head, "\n") {
		key, value, _ := strings.Cut(line, ": ")
		switch key {
		case "title":
			p.title = value
		case "desc":
			p.desc = value
		default:
			return page{}, fmt.Errorf("%s: unknown header %q", name, key)
		}
	}
	if p.title == "" || p.desc == "" {
		return page{}, fmt.Errorf("%s: needs a title and a desc", name)
	}
	return p, nil
}

// Render is every page of the site, by its path under site/.
func Render() (map[string]string, error) {
	out := map[string]string{}
	for _, name := range standalone {
		p, err := load(name)
		if err != nil {
			return nil, err
		}
		out[name] = render(name, p, -1, 0)
	}
	for si, s := range sections {
		for pi, e := range s.pages {
			p, err := load(e.path)
			if err != nil {
				return nil, err
			}
			out[e.path] = render(e.path, p, si, pi)
		}
	}
	return out, nil
}

func render(name string, p page, si, pi int) string {
	// root leads from this page to the site's top. In a source, "@x" in a
	// link means x from the top.
	root := strings.Repeat("../", strings.Count(name, "/"))
	if name == "404.html" {
		root = base
	}
	link := func(to string) string { return root + to }

	var sec *section
	if si >= 0 {
		sec = &sections[si]
	}
	class := "wide"
	switch {
	case name == "index.html":
		class = "home"
	case sec != nil && len(sec.pages) > 1:
		class = "with-side"
	}

	var b strings.Builder
	title := p.title + " | janetcode"
	if name == "index.html" {
		title = p.title
	}
	fmt.Fprintf(&b, `<!doctype html>
<!-- Written by site/gen from site/gen/pages/%s. Edit that, then: go run ./site/gen -->
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>%s</title>
<meta name="description" content="%s">
<link rel="stylesheet" href="%s">
<link rel="icon" href="data:,">
<script>try{var t=localStorage.getItem("janetcode-theme");if(t==="light"||t==="dark")document.documentElement.setAttribute("data-theme",t)}catch(e){}</script>
</head>
<body>
<a class="skip" href="#main">Skip to the text</a>
<header class="top">
<a class="brand" href="%s">janetcode</a>
<nav aria-label="Site">
`, name, html.EscapeString(title), html.EscapeString(p.desc), link("css/style.css"), link("index.html"))
	for i, s := range sections {
		current := ""
		if i == si {
			current = ` aria-current="true"`
			if len(s.pages) == 1 {
				current = ` aria-current="page"`
			}
		}
		fmt.Fprintf(&b, "<a href=\"%s\"%s>%s</a>\n", link(s.pages[0].path), current, s.name)
	}
	fmt.Fprintf(&b, "<a href=\"%s\">GitHub</a>\n</nav>\n<button type=\"button\" id=\"theme-toggle\" hidden></button>\n</header>\n", repo)
	fmt.Fprintf(&b, "<div class=\"page %s\">\n", class)

	if class == "with-side" {
		tag := "ul"
		if sec.numbered {
			tag = "ol"
		}
		fmt.Fprintf(&b, "<nav class=\"side\" aria-label=\"%s pages\">\n<%s>\n", sec.name, tag)
		for i, e := range sec.pages {
			current, n := "", ""
			if i == pi {
				current = ` aria-current="page"`
			}
			if sec.numbered {
				n = fmt.Sprintf(`<span class="n">%d</span> `, i)
				if i == 0 {
					n = `<span class="n" aria-hidden="true">&#8801;</span> `
				}
			}
			fmt.Fprintf(&b, "<li><a href=\"%s\"%s>%s<span class=\"t\">%s</span></a></li>\n", link(e.path), current, n, e.nav)
		}
		fmt.Fprintf(&b, "</%s>\n</nav>\n", tag)
	}

	b.WriteString("<main id=\"main\">\n")
	if sec != nil && sec.numbered && pi > 0 {
		fmt.Fprintf(&b, "<p class=\"step-of\">Step %d of %d</p>\n", pi, len(sec.pages)-1)
	}
	body := strings.ReplaceAll(p.body, "<!--commands-->", commandTable())
	body = strings.ReplaceAll(body, `href="@`, `href="`+root)
	b.WriteString(shortCode.ReplaceAllStringFunc(body, func(m string) string {
		if !strings.Contains(m, "-") {
			return m
		}
		return `<code class="nw">` + strings.TrimPrefix(m, "<code>")
	}))

	if sec != nil && len(sec.pages) > 1 {
		b.WriteString("<nav class=\"pager\" aria-label=\"Previous and next\">\n")
		if pi > 0 {
			e := sec.pages[pi-1]
			fmt.Fprintf(&b, "<a class=\"prev\" href=\"%s\"><small>Previous</small>%s</a>\n", link(e.path), e.nav)
		}
		if pi+1 < len(sec.pages) {
			e := sec.pages[pi+1]
			fmt.Fprintf(&b, "<a class=\"next\" href=\"%s\" rel=\"next\"><small>Next</small>%s</a>\n", link(e.path), e.nav)
		} else if sec.numbered {
			fmt.Fprintf(&b, "<a class=\"next\" href=\"%s\"><small>Where to go now</small>Features</a>\n", link("features/index.html"))
		}
		b.WriteString("</nav>\n")
	}

	fmt.Fprintf(&b, `</main>
</div>
<footer>
<span>janetcode, a coding agent for the terminal.</span>
<a href="%s">Source and issues</a>
<a href="%s">Help</a>
</footer>
<script src="%s"></script>
<script src="%s"></script>
`, repo, link("help.html"), link("js/theme.js"), link("js/copy.js"))
	if strings.HasPrefix(name, "reference/") {
		fmt.Fprintf(&b, "<script src=\"%s\"></script>\n", link("js/filter.js"))
	}
	b.WriteString("</body>\n</html>\n")
	return b.String()
}

// shortCode is a short piece of code on one line. With a hyphen in it, a
// browser would break it after the hyphen ("-" / "-doctor"), so it is
// marked to stay whole.
var shortCode = regexp.MustCompile(`<code>[^<\n]{1,28}</code>`)

// commandTable lists every slash command from the program's own table, so
// the reference cannot fall behind it.
func commandTable() string {
	alias := map[string][]string{}
	for from, to := range slash.Aliases {
		alias[to] = append(alias[to], from)
	}
	var b strings.Builder
	table := func(title, id string, keep func(slash.Command) bool) {
		fmt.Fprintf(&b, "<h2 id=\"%s\">%s</h2>\n<div class=\"scroll\"><table>\n<thead><tr><th scope=\"col\">Command</th><th scope=\"col\">What it does</th></tr></thead>\n<tbody>\n", id, title)
		var rows []slash.Command
		for _, c := range slash.Commands {
			if keep(c) {
				rows = append(rows, c)
			}
		}
		if id == "everyday" {
			rows = rows[:0]
			for _, e := range slash.Everyday {
				c, _ := slash.Lookup(e.Name)
				c.Help = e.Short
				rows = append(rows, c)
			}
		}
		for _, c := range rows {
			fmt.Fprintf(&b, "<tr><td><code>%s</code>", html.EscapeString(c.Name))
			if c.Args != "" {
				fmt.Fprintf(&b, " <code>%s</code>", html.EscapeString(c.Args))
			}
			also := alias[c.Name]
			if len(also) > 0 {
				slices.Sort(also)
				fmt.Fprintf(&b, "<br>also <code>%s</code>", html.EscapeString(strings.Join(also, " ")))
			}
			fmt.Fprintf(&b, "</td><td>%s</td></tr>\n", html.EscapeString(c.Help))
		}
		b.WriteString("</tbody>\n</table></div>\n")
	}
	table("Everyday commands", "everyday", func(c slash.Command) bool { return c.Rank > 0 })
	table("All the others", "others", func(c slash.Command) bool { return c.Rank == 0 })
	return b.String()
}

func main() {
	dir := "site"
	if _, err := os.Stat(filepath.Join(dir, "gen")); err != nil {
		fmt.Fprintln(os.Stderr, "gen: run from the top of the repository: go run ./site/gen")
		os.Exit(1)
	}
	pages, err := Render()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gen:", err)
		os.Exit(1)
	}
	for name, text := range pages {
		to := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			fmt.Fprintln(os.Stderr, "gen:", err)
			os.Exit(1)
		}
		if err := os.WriteFile(to, []byte(text), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "gen:", err)
			os.Exit(1)
		}
	}
}
