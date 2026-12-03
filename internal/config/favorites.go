package config

import "strings"

// A favorite model is written "provider model", the two-word form /model
// takes, because a model id may itself hold slashes ("deepseek/deepseek-v4")
// and "provider/model" would be ambiguous.

// FavoriteRef is how a provider and model are written in favorite_models.
func FavoriteRef(provider, model string) string { return provider + " " + model }

// SplitFavorite is FavoriteRef reversed; ok is false for an entry that is
// not two words (a hand-edit gone wrong), which callers skip.
func SplitFavorite(ref string) (provider, model string, ok bool) {
	f := strings.Fields(ref)
	if len(f) != 2 {
		return "", "", false
	}
	return f[0], f[1], true
}

// IsFavorite reports whether the pair is in favorite_models.
func (c *Config) IsFavorite(provider, model string) bool {
	if c == nil {
		return false
	}
	want := FavoriteRef(provider, model)
	for _, f := range c.FavoriteModels {
		if strings.Join(strings.Fields(f), " ") == want {
			return true
		}
	}
	return false
}

// ToggleFavorite adds the pair, or removes it when it is already there,
// and reports whether it is a favorite now. It changes the slice in
// memory only; the caller saves it.
func (c *Config) ToggleFavorite(provider, model string) bool {
	want := FavoriteRef(provider, model)
	out := make([]string, 0, len(c.FavoriteModels)+1)
	found := false
	for _, f := range c.FavoriteModels {
		if strings.Join(strings.Fields(f), " ") == want {
			found = true
			continue
		}
		out = append(out, f)
	}
	if !found {
		out = append(out, want)
	}
	c.FavoriteModels = out
	return !found
}
