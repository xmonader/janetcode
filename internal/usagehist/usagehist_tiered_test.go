package usagehist

import (
	"context"
	"math"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

func tiered(boundary int) *llm.Price {
	return &llm.Price{Input: 0.4, Output: 1.6, Tiers: []llm.PriceTier{
		{MaxPrompt: boundary, Input: 0.4, Output: 1.6},
		{MaxPrompt: 1_000_000, Input: 1.2, Output: 4.8},
	}}
}

func usageLine(in, out int) string {
	return `,"model":"t","usage":{"input_tokens":` + strconv.Itoa(in) + `,"output_tokens":` + strconv.Itoa(out) + `}`
}

// costOf writes one session of calls (input, output tokens each, none
// carrying a provider cost) and prices its one day.
func costOf(t *testing.T, calls [][2]int, p *llm.Price, cache string) Cost {
	t.Helper()
	dir := t.TempDir()
	var evs [][3]string
	for _, c := range calls {
		evs = append(evs, [3]string{"2026-12-03 10:00", "usage", usageLine(c[0], c[1])})
	}
	writeSession(t, dir, "20261203-100000-tttttt", "/p", "t", evs...)
	rep, err := Load(context.Background(), dir, "", cache, now)
	if err != nil || len(rep.Days) != 1 {
		t.Fatalf("load: %v %+v", err, rep)
	}
	return rep.Days[0].Cost(func(string) *llm.Price { return p })
}

// A 100k call and a 300k call are billed at different tiers. Pricing
// their 400k sum at one tier, or at their 200k average, is wrong; each
// call at its own tier is what matches the bill. The second pass reads
// the cache and must agree.
func TestBucketCostPricesTieredModelPerCall(t *testing.T) {
	calls := [][2]int{{100_000, 1000}, {300_000, 1000}}
	want := (0.1*0.4 + 0.001*1.6) + (0.3*1.2 + 0.001*4.8)
	cache := filepath.Join(t.TempDir(), "c.json")
	for pass := 0; pass < 2; pass++ {
		c := costOf(t, calls, tiered(256_000), cache)
		if math.Abs(c.USD-want) > 1e-9 || !c.Estimated || c.Unpriced {
			t.Fatalf("pass %d: cost = %+v, want $%v", pass, c, want)
		}
	}
}

// The edge itself belongs to the lower tier (a prompt of exactly 256000
// fits it) and one token more to the higher.
func TestBucketCostTierEdgeIsInclusive(t *testing.T) {
	at := costOf(t, [][2]int{{256_000, 0}}, tiered(256_000), "")
	over := costOf(t, [][2]int{{256_001, 0}}, tiered(256_000), "")
	if math.Abs(at.USD-0.256*0.4) > 1e-9 || math.Abs(over.USD-0.256001*1.2) > 1e-9 {
		t.Fatalf("at=%v over=%v", at.USD, over.USD)
	}
}

// A tier boundary that is not one of the band edges cuts a band; the
// band is then priced at its average call rather than all at one tier.
func TestBucketCostBoundaryInsideABand(t *testing.T) {
	// Boundary 150k sits inside the (128k,200k] band. Calls of 140k and
	// 160k average 150k, which fits the lower tier.
	c := costOf(t, [][2]int{{140_000, 0}, {160_000, 0}}, tiered(150_000), "")
	if math.Abs(c.USD-0.3*0.4) > 1e-9 {
		t.Fatalf("cost = %v, want the average call at the first tier", c.USD)
	}
}

// A flat price still prices the total, whatever the call sizes.
func TestBucketCostFlatPriceUnchanged(t *testing.T) {
	flat := &llm.Price{Input: 1, Output: 2}
	c := costOf(t, [][2]int{{100_000, 1000}, {300_000, 1000}}, flat, "")
	if want := 0.4 + 0.002*2; math.Abs(c.USD-want) > 1e-9 {
		t.Fatalf("cost = %v, want %v", c.USD, want)
	}
}
