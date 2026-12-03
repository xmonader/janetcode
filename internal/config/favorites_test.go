package config

import "testing"

func TestToggleFavorite(t *testing.T) {
	c := &Config{}
	if !c.ToggleFavorite("or", "deepseek/v4") || !c.IsFavorite("or", "deepseek/v4") {
		t.Fatal("first toggle should add")
	}
	if c.IsFavorite("other", "deepseek/v4") {
		t.Fatal("the same model on another provider is a different favorite")
	}
	c.ToggleFavorite("or", "second")
	if c.ToggleFavorite("or", "deepseek/v4") {
		t.Fatal("second toggle should remove")
	}
	if len(c.FavoriteModels) != 1 || c.FavoriteModels[0] != "or second" {
		t.Fatalf("list = %v", c.FavoriteModels)
	}
}

func TestSplitFavoriteRejectsMalformed(t *testing.T) {
	if p, m, ok := SplitFavorite("or deepseek/v4"); !ok || p != "or" || m != "deepseek/v4" {
		t.Fatalf("got %q %q %v", p, m, ok)
	}
	for _, bad := range []string{"", "one", "a b c"} {
		if _, _, ok := SplitFavorite(bad); ok {
			t.Errorf("%q should not split", bad)
		}
	}
	var nilCfg *Config
	if nilCfg.IsFavorite("a", "b") {
		t.Fatal("nil config has no favorites")
	}
}
