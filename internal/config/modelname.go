package config

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Finding the model a person means. A subagent's model is named the way
// people say it ("glm 5.3 flash"), by the user through the session's
// model or by a profile file. The rule is that the answer is that model
// or an error, never another one: sending an unknown name to the active
// provider let an endpoint pick something else and nobody was told.

// ListModelsFunc asks one configured provider which model ids it serves.
type ListModelsFunc func(ctx context.Context, provider string) ([]string, error)

// listTimeout bounds asking the providers for their lists.
const listTimeout = 5 * time.Second

// maxSuggestions is how many ids an error names.
const maxSuggestions = 5

// ResolveModelName finds the provider and exact model id meant by name.
// An exact id always wins, then an alias or slot name, then the same
// words ignoring case, spaces, dots, dashes and the vendor prefix, with
// version numbers and variant suffixes matching exactly. An id of the
// vendor/model form that nothing here lists is passed on as written.
// list, when set, is asked only if nothing known locally matches.
func (c *Config) ResolveModelName(ctx context.Context, name string, list ListModelsFunc) (provider, model string, err error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", "", errors.New("no model named")
	}
	provider, model, err = c.resolveName(ctx, name, list, false)
	if err != nil {
		return "", "", err
	}
	if !c.Managed.ModelAllowed(model) {
		return "", "", c.Managed.Refusal(fmt.Sprintf("model %q", model))
	}
	return provider, model, nil
}

// resolveName is ResolveModelName before the policy. fromConfig marks a
// name the user wrote as an alias or slot target: it is resolved the same
// way, but one nothing knows is sent on, as the config always allowed.
func (c *Config) resolveName(ctx context.Context, name string, list ListModelsFunc, fromConfig bool) (string, string, error) {
	known := c.knownModels()
	if p, m, ok := c.pickExact(known, name); ok {
		return p, m, nil
	}
	if vendorID(name) {
		return c.sendOn(name)
	}
	if !fromConfig {
		if target := c.aliasTarget(name); target != "" {
			p, m, err := c.resolveName(ctx, target, list, true)
			if err != nil {
				return "", "", fmt.Errorf("model alias %q: %w", name, err)
			}
			return p, m, nil
		}
	}
	// One plain word ("deepseek", "flash") says too little to be settled
	// by what happens to be listed here; the providers are asked first.
	want := modelWords(name)
	bare := len(want) == 1 && want[0].kind == wordText
	if !bare || list == nil {
		if p, m, ok, err := c.pickSpoken(known, name); ok || err != nil {
			return p, m, err
		}
	}
	var listErr error
	if list != nil {
		listErr = c.listModels(ctx, list)
		known = c.knownModels()
		if p, m, ok := c.pickExact(known, name); ok {
			return p, m, nil
		}
		if p, m, ok, err := c.pickSpoken(known, name); ok || err != nil {
			return p, m, err
		}
	}
	if fromConfig && !strings.ContainsFunc(name, unicode.IsSpace) {
		return c.sendOn(name)
	}
	msg := fmt.Sprintf("no model matches %q", shown(name))
	if near := closest(known, name); len(near) > 0 {
		msg += ". Closest: " + strings.Join(near, ", ") + ". Use one of these ids exactly, or ask the user"
	} else {
		msg += ". Ask the user for the exact model id"
	}
	if listErr != nil {
		msg += " (some model lists could not be read: " + listErr.Error() + ")"
	}
	return "", "", errors.New(msg)
}

func (c *Config) sendOn(name string) (string, string, error) {
	p, ok := c.RouteFor(name)
	if !ok {
		return "", "", fmt.Errorf("no configured provider serves %q; add one with /connect, or route it in the config", shown(name))
	}
	return p, name, nil
}

// vendorID reports a name written as vendor/model.
func vendorID(name string) bool {
	v, m, ok := strings.Cut(name, "/")
	return ok && v != "" && m != "" && !strings.ContainsFunc(name, unicode.IsSpace)
}

// aliasTarget is what model_aliases, else a model slot, calls name.
func (c *Config) aliasTarget(name string) string {
	want := squash(name)
	for _, a := range c.AliasNames() {
		if squash(a) == want {
			return strings.TrimSpace(c.ModelAliases[a])
		}
	}
	for _, s := range SlotNames {
		if s == want {
			return c.SlotModel(s)
		}
	}
	return ""
}

// AliasNames are the user's model aliases, sorted.
func (c *Config) AliasNames() []string {
	out := make([]string, 0, len(c.ModelAliases))
	for a, target := range c.ModelAliases {
		if strings.TrimSpace(a) != "" && strings.TrimSpace(target) != "" {
			out = append(out, a)
		}
	}
	sort.Strings(out)
	return out
}

func squash(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// knownModel is a model id this configuration knows of. provider is the
// one that serves it, empty when the config names the id and not where.
type knownModel struct{ id, provider string }

func (c *Config) knownModels() []knownModel {
	var out []knownModel
	seen := map[knownModel]bool{}
	add := func(provider, id string) {
		id = strings.TrimSpace(id)
		// A name ending in punctuation is a prefix, not a model.
		if id == "" || strings.ContainsAny(id[len(id)-1:], "-/:._*") || strings.ContainsFunc(id, unicode.IsSpace) {
			return
		}
		if provider != "" {
			p, ok := c.Providers[provider]
			if !ok || !c.Managed.ProviderAllowed(provider, p.Type) {
				return
			}
		}
		k := knownModel{id, provider}
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	add(c.Provider, c.Model)
	for _, name := range c.ProviderNames() {
		p := c.Providers[name]
		add(name, p.Model)
		for _, id := range p.Models {
			add(name, id)
		}
		ids, _ := c.Listed.get(name)
		for _, id := range ids {
			add(name, id)
		}
	}
	for _, f := range c.FavoriteModels {
		if fields := strings.Fields(f); len(fields) == 2 {
			add(fields[0], fields[1])
		}
	}
	// Ids the config names without saying where, unless placed above.
	placed := map[string]bool{}
	for _, k := range out {
		placed[k.id] = true
	}
	unplaced := func(id string) {
		if !placed[id] {
			add("", id)
		}
	}
	for _, s := range SlotNames {
		unplaced(c.SlotModel(s))
	}
	for _, id := range c.FallbackModels {
		unplaced(id)
	}
	for id := range c.Models {
		unplaced(id)
	}
	// A route names a model or a prefix of one; a key that starts another
	// known id is the second.
	for id, name := range c.Routes {
		if !slices.ContainsFunc(out, func(k knownModel) bool { return k.id != id && strings.HasPrefix(k.id, id) }) {
			add(name, id)
		}
	}
	return out
}

// pickExact takes the id as written, ignoring case only when no id is
// written that way.
func (c *Config) pickExact(known []knownModel, name string) (string, string, bool) {
	for _, same := range []func(a, b string) bool{func(a, b string) bool { return a == b }, strings.EqualFold} {
		var hits []knownModel
		for _, k := range known {
			if same(k.id, name) {
				hits = append(hits, k)
			}
		}
		if len(hits) > 0 {
			p := c.serving(hits)
			return p, hits[0].id, p != ""
		}
	}
	return "", "", false
}

// serving picks the provider for one id: the config's own route, else the
// session's provider if it lists the id, else one that does.
func (c *Config) serving(hits []knownModel) string {
	id := hits[0].id
	if p, ok := c.routeEntry(id); ok {
		return p
	}
	var listing []string
	for _, k := range hits {
		if k.provider != "" {
			listing = append(listing, k.provider)
		}
	}
	routed, _ := c.RouteFor(id)
	switch {
	case slices.Contains(listing, c.Provider):
		return c.Provider
	case len(listing) == 0 || slices.Contains(listing, routed):
		return routed
	}
	sort.Strings(listing)
	return listing[0]
}

// pickSpoken matches the words of name against the known ids. One model
// is an answer; several are an error naming them.
func (c *Config) pickSpoken(known []knownModel, name string) (string, string, bool, error) {
	want := modelWords(name)
	if len(want) == 0 {
		return "", "", false, nil
	}
	var all, whole []knownModel
	bare := len(want) == 1 && want[0].kind == wordText
	for _, k := range known {
		ok, everyWord := spokenMatch(want, k.id)
		// One plain word means any model carrying it: several of those,
		// whatever their suffixes, are several answers.
		if bare && hasWord(k.id, want[0]) {
			all = append(all, k)
		} else if !bare && ok {
			all = append(all, k)
		}
		if ok && everyWord {
			whole = append(whole, k)
		}
	}
	// An id that says nothing more than was asked beats one that does.
	if len(whole) > 0 {
		all = whole
	}
	if len(all) == 0 {
		return "", "", false, nil
	}
	// The same model under different vendor prefixes at different
	// providers is one model: the session's provider's, else the first.
	sort.SliceStable(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if (a.provider == c.Provider) != (b.provider == c.Provider) {
			return a.provider == c.Provider
		}
		return a.id < b.id
	})
	pick := all[0]
	var ids []string
	oneModel := true
	for _, k := range all {
		if !strings.EqualFold(baseName(k.id), baseName(pick.id)) || (k.provider == pick.provider && k.id != pick.id) {
			oneModel = false
		}
		if !slices.Contains(ids, shown(k.id)) {
			ids = append(ids, shown(k.id))
		}
	}
	if !oneModel && len(ids) > 1 {
		sort.Strings(ids)
		more := ""
		if len(ids) > maxSuggestions {
			more = fmt.Sprintf(" and %d more", len(ids)-maxSuggestions)
			ids = ids[:maxSuggestions]
		}
		return "", "", false, fmt.Errorf("%q matches several models: %s%s. Use one of these ids exactly, or ask the user which", shown(name), strings.Join(ids, ", "), more)
	}
	var hits []knownModel
	for _, k := range known {
		if k.id == pick.id {
			hits = append(hits, k)
		}
	}
	p := c.serving(hits)
	return p, pick.id, p != "", nil
}

// hasWord reports w in the id, its vendor prefix included.
func hasWord(id string, w modelWord) bool {
	return slices.Contains(modelWords(id), w)
}

// modelWord is one part of a model's name. A number is a version ("5.3",
// also written 5-3); a date is four or more digits and what follows them.
type modelWord struct {
	s    string
	kind int
}

const (
	wordText = iota
	wordNumber
	wordDate
)

func modelWords(s string) []modelWord {
	var out []modelWord
	add := func(t string) {
		if t == "" {
			return
		}
		w := modelWord{s: t}
		if unicode.IsDigit(rune(t[0])) {
			w.kind = wordNumber
			if len(t) >= 4 && !strings.Contains(t, ".") {
				w.kind = wordDate
			}
			if n := len(out); n > 0 && out[n-1].kind != wordText {
				if out[n-1].kind == wordDate {
					w.kind = wordDate
				} else if w.kind == wordNumber {
					out[n-1].s += "." + t
					return
				}
			}
		}
		out = append(out, w)
	}
	r := []rune(strings.ToLower(s))
	start := 0
	for i := 0; i <= len(r); i++ {
		var cut, skip bool
		switch {
		case i == len(r):
			cut = true
		case r[i] == '.':
			// A dot between digits is part of a version.
			cut = i == 0 || i+1 == len(r) || !unicode.IsDigit(r[i-1]) || !unicode.IsDigit(r[i+1])
			skip = cut
		case !unicode.IsLetter(r[i]) && !unicode.IsDigit(r[i]):
			cut, skip = true, true
		case i > start:
			cut = unicode.IsDigit(r[i]) != unicode.IsDigit(r[i-1]) && r[i-1] != '.'
		}
		if !cut {
			continue
		}
		if t := string(r[start:i]); t != "the" && t != "model" {
			add(t)
		}
		start = i
		if skip {
			start = i + 1
		}
	}
	return out
}

func baseName(id string) string { return id[strings.LastIndexByte(id, '/')+1:] }

// spokenMatch reports whether id is what want names. Every word asked for
// is in it, the versions and dates are the same (versions may be left
// out altogether), and it says nothing more except a leading family name
// ("claude" for "sonnet") and the letter before a version ("v4"): a word
// after those, such as flash, mini or free, is a different model.
// everyWord reports that nothing at all was left out.
func spokenMatch(want []modelWord, id string) (ok, everyWord bool) {
	have := modelWords(baseName(id))
	vendor := ""
	if i := strings.LastIndexByte(id, '/'); i >= 0 {
		vendor = squash(id[:i])
	}
	of := func(ws []modelWord, kind int) []string {
		var out []string
		for _, w := range ws {
			if w.kind == kind {
				out = append(out, w.s)
			}
		}
		sort.Strings(out)
		return out
	}
	if !slices.Equal(of(want, wordDate), of(have, wordDate)) {
		return false, false
	}
	numbers := of(want, wordNumber)
	if len(numbers) > 0 && !slices.Equal(numbers, of(have, wordNumber)) {
		return false, false
	}
	used := make([]bool, len(have))
	first := len(have)
	take := func(w modelWord) bool {
		for i, h := range have {
			if !used[i] && h == w {
				used[i], first = true, min(first, i)
				return true
			}
		}
		return false
	}
	for i := 0; i < len(want); i++ {
		switch w := want[i]; {
		case take(w):
		case w.kind == wordText && w.s == vendor:
		case w.kind == wordText && i+1 < len(want) && w.s+want[i+1].s == vendor:
			i++
		default:
			return false, false
		}
	}
	everyWord = true
	number := false
	for i, h := range have {
		number = number || h.kind != wordText
		if used[i] {
			continue
		}
		everyWord = false
		versionLetter := (h.s == "v" || h.s == "k" || h.s == "m") && i+1 < len(have) && have[i+1].kind == wordNumber
		if h.kind == wordText && !versionLetter && (number || i > first) {
			return false, false
		}
	}
	return true, everyWord
}

// closest are up to maxSuggestions known ids sharing the most with name.
func closest(known []knownModel, name string) []string {
	want := modelWords(name)
	score := map[string]int{}
	for _, k := range known {
		have := modelWords(k.id)
		for _, w := range want {
			if slices.Contains(have, w) {
				// A shared name says more than a shared number.
				score[k.id] += 1
				if w.kind == wordText && len(w.s) > 1 {
					score[k.id] += 2
				}
			}
		}
	}
	ids := make([]string, 0, len(score))
	for id := range score {
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		for _, k := range known {
			if !slices.Contains(ids, k.id) {
				ids = append(ids, k.id)
			}
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := ids[i], ids[j]
		if score[a] != score[b] {
			return score[a] > score[b]
		}
		if len(a) != len(b) {
			return len(a) < len(b)
		}
		return a < b
	})
	ids = ids[:min(len(ids), maxSuggestions)]
	for i := range ids {
		ids[i] = shown(ids[i])
	}
	return ids
}

// shown makes a name from a provider's list or a model's call fit to put
// in a message: no control characters, not endless.
func shown(s string) string {
	s = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s)
	if len(s) > 100 {
		s = s[:100] + "..."
	}
	return s
}

// listModels asks the configured providers that can be asked for the
// lists not already held. It returns the first failure by name, without
// the provider's own words.
func (c *Config) listModels(ctx context.Context, list ListModelsFunc) error {
	lists := c.Listed
	if lists == nil {
		return nil // nowhere to keep an answer
	}
	lists.fetch.Lock()
	defer lists.fetch.Unlock()
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failed []string
	for _, name := range c.ProviderNames() {
		p := c.Providers[name]
		if !c.Managed.ProviderAllowed(name, p.Type) || (name != c.Provider && len(p.Keys()) == 0 && p.NeedsKey()) {
			continue
		}
		if _, fresh := lists.get(name); fresh {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			// A provider that ignores the deadline is not waited for.
			done := make(chan []string, 1)
			go func() {
				ids, err := list(ctx, name)
				if err != nil {
					mu.Lock()
					failed = append(failed, name)
					mu.Unlock()
					ids = nil
				}
				done <- ids
			}()
			select {
			case ids := <-done:
				lists.Put(name, ids)
			case <-ctx.Done():
				lists.Put(name, nil)
				mu.Lock()
				failed = append(failed, name)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if len(failed) == 0 {
		return nil
	}
	sort.Strings(failed)
	return errors.New(strings.Join(slices.Compact(failed), ", "))
}
