package main

import (
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// siteFiles is every published file under site/, by its slash path there.
func siteFiles(t *testing.T) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir("..", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "gen" {
				return filepath.SkipDir
			}
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel("..", p)
		files[filepath.ToSlash(rel)] = string(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 20 {
		t.Fatalf("only %d files found under site/", len(files))
	}
	return files
}

// The committed pages are what the generator writes, and there is no page
// it does not write: a hand edit to the output would be lost.
func TestPagesAreUpToDate(t *testing.T) {
	want, err := Render()
	if err != nil {
		t.Fatal(err)
	}
	have := siteFiles(t)
	for name, text := range want {
		// A checkout with core.autocrlf has other line endings.
		if strings.ReplaceAll(have[name], "\r\n", "\n") != text {
			t.Errorf("site/%s is out of date: go run ./site/gen", name)
		}
	}
	for name := range have {
		if _, ok := want[name]; !ok && strings.HasSuffix(name, ".html") {
			t.Errorf("site/%s has no source in site/gen/pages", name)
		}
	}
	err = fs.WalkDir(sources, "pages", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if _, ok := want[strings.TrimPrefix(p, "pages/")]; !ok {
				t.Errorf("%s is in no section, so no page is written for it", p)
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

var (
	comment = regexp.MustCompile(`(?s)<!--.*?-->`)
	tagRE   = regexp.MustCompile(`<([a-zA-Z][a-zA-Z0-9]*)((?:\s+[^\s"'>/=]+(?:\s*=\s*"[^"]*")?)*)\s*/?>`)
	attrRE  = regexp.MustCompile(`([^\s"'>/=]+)\s*=\s*"([^"]*)"`)
	cssURL  = regexp.MustCompile(`url\(|@import`)
)

type tag struct {
	name  string
	attrs map[string]string
}

func tags(page string) []tag {
	var out []tag
	for _, m := range tagRE.FindAllStringSubmatch(comment.ReplaceAllString(page, ""), -1) {
		t := tag{name: strings.ToLower(m[1]), attrs: map[string]string{}}
		for _, a := range attrRE.FindAllStringSubmatch(m[2], -1) {
			t.attrs[strings.ToLower(a[1])] = a[2]
		}
		out = append(out, t)
	}
	return out
}

// Every internal link and #fragment leads somewhere, from where the page is
// served, and nothing a page loads comes from another host.
func TestLinksResolveAndNothingIsExternal(t *testing.T) {
	files := siteFiles(t)
	ids := map[string]map[string]bool{}
	for name, text := range files {
		ids[name] = map[string]bool{}
		for _, tg := range tags(text) {
			if id := tg.attrs["id"]; id != "" {
				if ids[name][id] {
					t.Errorf("%s: id %q is used twice", name, id)
				}
				ids[name][id] = true
			}
		}
	}
	links := 0
	for name, text := range files {
		if strings.HasSuffix(name, ".css") && cssURL.MatchString(text) {
			t.Errorf("%s loads something with url() or @import", name)
		}
		if !strings.HasSuffix(name, ".html") {
			continue
		}
		for _, tg := range tags(text) {
			for _, attr := range []string{"href", "src", "srcset", "action"} {
				ref, ok := tg.attrs[attr]
				if !ok || strings.HasPrefix(ref, "data:") {
					continue
				}
				u, err := url.Parse(ref)
				if err != nil {
					t.Errorf("%s: %q: %v", name, ref, err)
					continue
				}
				if u.Scheme != "" || u.Host != "" {
					if tg.name != "a" || u.Scheme != "https" {
						t.Errorf("%s: <%s %s=%q>: only an https link may leave the site", name, tg.name, attr, ref)
					}
					continue
				}
				links++
				target := name
				switch {
				case u.Path == "":
				case strings.HasPrefix(u.Path, "/"):
					rest, ok := strings.CutPrefix(u.Path, base)
					if name != "404.html" || !ok {
						t.Errorf("%s: %q: absolute paths break file:// and other sub-paths", name, ref)
						continue
					}
					target = rest
				default:
					target = path.Join(path.Dir(name), u.Path)
				}
				if _, ok := files[target]; !ok {
					t.Errorf("%s: %q leads to %s, which does not exist", name, ref, target)
					continue
				}
				if u.Fragment != "" && !ids[target][u.Fragment] {
					t.Errorf("%s: %q: no id %q in %s", name, ref, u.Fragment, target)
				}
			}
		}
	}
	if links < 200 {
		t.Fatalf("only %d internal links checked; the tag reader is wrong", links)
	}
}

// Every page says what it is, in the ways a browser and a reader need.
func TestEveryPageHasItsBasics(t *testing.T) {
	titles := map[string]string{}
	title := regexp.MustCompile(`<title>([^<]+)</title>`)
	for name, text := range siteFiles(t) {
		if !strings.HasSuffix(name, ".html") {
			continue
		}
		var lang, desc, viewport string
		h1 := 0
		for _, tg := range tags(text) {
			switch {
			case tg.name == "html":
				lang = tg.attrs["lang"]
			case tg.name == "h1":
				h1++
			case tg.name == "meta" && tg.attrs["name"] == "description":
				desc = tg.attrs["content"]
			case tg.name == "meta" && tg.attrs["name"] == "viewport":
				viewport = tg.attrs["content"]
			}
		}
		m := title.FindStringSubmatch(text)
		switch {
		case m == nil:
			t.Errorf("%s: no title", name)
		case titles[m[1]] != "":
			t.Errorf("%s and %s share the title %q", name, titles[m[1]], m[1])
		default:
			titles[m[1]] = name
		}
		if lang == "" || desc == "" || viewport == "" {
			t.Errorf("%s: lang %q, description %q, viewport %q: all three are needed", name, lang, desc, viewport)
		}
		if h1 != 1 {
			t.Errorf("%s: %d h1 headings, want 1", name, h1)
		}
	}
}
