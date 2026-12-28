package tui

import (
	"errors"
	"fmt"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/config"
)

// Favorite models: the few a person flips between (a cheap one for chores,
// a strong one for the hard step). They live in the config's
// favorite_models list, are marked with /model fav or * in the model
// picker, and the next-favorite key (alt+j) or /model next|prev steps
// through them without opening a dialog.

// currentModelRef is the provider and model this session is on.
func (m *model) currentModelRef() (provider, mdl string) {
	return m.opts.Config.Provider, m.opts.Agent.Settings().Model
}

// saveFavorites writes the list; the in-memory config is already changed.
func (m *model) saveFavorites() error {
	if m.opts.ConfigPath == "" {
		return nil
	}
	list := m.opts.Config.FavoriteModels
	if list == nil {
		list = []string{}
	}
	return config.UpdateKey(m.opts.ConfigPath, "favorite_models", list)
}

// toggleFavoriteCurrent is /model fav.
func (m *model) toggleFavoriteCurrent() {
	if m.opts.Config == nil || m.opts.Agent == nil {
		m.transcript.errorf("favorite models need a config file")
		return
	}
	provider, mdl := m.currentModelRef()
	m.setFavorite(provider, mdl)
}

// setFavorite flips one model's mark, saves, and says what happened. A
// failed save is reported but the mark stays for this session.
func (m *model) setFavorite(provider, mdl string) {
	on := m.opts.Config.ToggleFavorite(provider, mdl)
	ref := mdl + " on " + provider
	msg := ref + " removed from favorites"
	if on {
		msg = "★ " + ref + " added to favorites"
	}
	if err := m.saveFavorites(); err != nil {
		m.transcript.errorf("could not save favorites: %v", err)
	}
	m.note(msg)
}

// keyNextFavorite is the next-favorite key.
func (m *model) keyNextFavorite(tea.KeyMsg) (tea.Cmd, bool) {
	m.cycleFavorite(1)
	return nil, true
}

// cycleFavorite switches to the favorite after (dir > 0) or before the
// current model, like /model <it> but for this session only. A favorite
// that cannot be reached (its provider was removed, or policy forbids it)
// is skipped; the error shows only if none works. When the current model
// is not a favorite, cycling starts at the first (or last) one.
func (m *model) cycleFavorite(dir int) {
	if m.opts.Config == nil || m.opts.Agent == nil {
		m.transcript.errorf("favorite models need a config file")
		return
	}
	if m.turn.running || m.pending != nil {
		// The provider is swapped in place under the running turn.
		m.note("wait for the current turn to finish before switching model")
		return
	}
	var favs [][2]string
	for _, f := range m.opts.Config.FavoriteModels {
		if p, mdl, ok := config.SplitFavorite(f); ok {
			favs = append(favs, [2]string{p, mdl})
		}
	}
	if len(favs) == 0 {
		m.note("no favorite models yet: /model fav marks the current one, or press * in /model")
		return
	}
	cp, cm := m.currentModelRef()
	pos := -1
	for i, f := range favs {
		if f[0] == cp && f[1] == cm {
			pos = i
		}
	}
	if pos >= 0 && len(favs) == 1 {
		m.note("★ " + cm + " is the only favorite")
		return
	}
	step, n := 1, len(favs)
	start := pos + 1
	if dir < 0 {
		step = -1
		start = pos - 1
		if pos < 0 {
			start = n - 1
		}
	}
	var last error
	for i := 0; i < n; i++ {
		f := favs[((start+i*step)%n+n)%n]
		if f[0] == cp && f[1] == cm {
			continue
		}
		if err := m.switchModel(config.FavoriteRef(f[0], f[1]), false); err != nil {
			last = err
			continue
		}
		m.note(fmt.Sprintf("model → %s on %s (favorite, this session only)", f[1], f[0]))
		m.refresh(false)
		return
	}
	if last == nil {
		last = errors.New("no other favorite to switch to")
	}
	m.transcript.errorf("favorite models: %v", last)
	m.refresh(false)
}

// toggleFavoriteRow is * in the model picker: mark or unmark the
// highlighted model, on the provider its row belongs to.
func (m *model) toggleFavoriteRow() {
	c := m.connect
	rows, idx := m.visible()
	if len(rows) == 0 || rows[idx].typed {
		return
	}
	r := rows[idx]
	provider := r.provider
	if provider == "" {
		provider = c.name
	}
	m.setFavorite(provider, r.name)
	on := m.opts.Config.IsFavorite(provider, r.name)
	for i := range c.models {
		if c.models[i].name == r.name && (c.models[i].provider == r.provider) {
			c.models[i].fav = on
		}
	}
	m.refresh(false)
}
