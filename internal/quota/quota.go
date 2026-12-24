// Package quota asks a provider how much of a subscription window or a
// prepaid balance is left, and when it resets.
//
// Only providers whose endpoint is known are asked (see endpoints), and a
// key goes nowhere but to the host the user configured for it, matched
// exactly, over https, with no redirect followed. JANETCODE_OFFLINE stops
// every request.
package quota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/xmonader/janetcode/internal/config"
)

// timeout bounds one report: every request it makes together.
const timeout = 8 * time.Second

// Window is one limit that fills up and empties again.
type Window struct {
	// Name is "5-hour", "weekly", "monthly" and the like; Short is the
	// same in the few columns the status line has.
	Name, Short string
	// Used is the percentage already spent, 0 to 100 (never what is left).
	Used float64
	// Resets is when the window empties; zero when the provider does not say.
	Resets time.Time
}

// Balance is prepaid money in one currency, as the provider writes it.
type Balance struct {
	Label, Currency, Amount string
}

// Report is what one provider answered.
type Report struct {
	Provider string
	Plan     string
	Windows  []Window
	Balances []Balance
	// Exhausted is set when the provider says the balance cannot pay for
	// another call.
	Exhausted bool
	// Notes are further lines, already worded.
	Notes []string
	// Err is why there is nothing to show.
	Err error
}

// Target is one configured provider with a known endpoint.
type Target struct {
	Name string
	prov config.Provider
	base *url.URL
	get  func(context.Context, *Client, Target, string) (Report, error)
}

// endpoints is every host that can be asked, by exact name.
var endpoints = map[string]func(context.Context, *Client, Target, string) (Report, error){
	"api.z.ai":         zai,
	"open.bigmodel.cn": zai,
	"api.kimi.com":     kimi,
	"api.kimi.ai":      kimi,
	"api.deepseek.com": deepseek,
	"openrouter.ai":    openRouter,
}

// TargetFor is the provider called name, if it can be asked: its base URL
// is https on a known host and it has a key.
func TargetFor(name string, p config.Provider) (Target, bool) {
	u, err := url.Parse(strings.TrimSpace(p.BaseURL))
	if err != nil || u.Scheme != "https" || (u.Port() != "" && u.Port() != "443") || u.User != nil {
		return Target{}, false
	}
	get := endpoints[strings.ToLower(u.Hostname())]
	if get == nil || len(p.Keys()) == 0 {
		return Target{}, false
	}
	return Target{Name: name, prov: p, base: u, get: get}, true
}

// Targets is every configured provider that can be asked, by name, with
// the active one first. Two entries on one host with one key are one
// account, asked once.
func Targets(cfg *config.Config, active string) []Target {
	if cfg == nil {
		return nil
	}
	names := cfg.ProviderNames()
	sort.SliceStable(names, func(i, j int) bool { return names[i] == active && names[j] != active })
	var out []Target
	seen := map[string]bool{}
	for _, n := range names {
		t, ok := TargetFor(n, cfg.Providers[n])
		if !ok {
			continue
		}
		id := strings.ToLower(t.base.Hostname()) + "\x00" + t.prov.Keys()[0]
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, t)
	}
	return out
}

// Offline reports whether the environment forbids these lookups.
func Offline() bool { return os.Getenv("JANETCODE_OFFLINE") != "" }

// Client fetches reports. The zero value uses the default transport, which
// carries the user's proxy and extra certificate authorities.
type Client struct {
	// Transport, when set, replaces it (tests).
	Transport http.RoundTripper
}

// Fetch asks t for its report. A failure is in Report.Err, worded without
// the key or the reply's body.
func (c *Client) Fetch(ctx context.Context, t Target) Report {
	if Offline() {
		return Report{Provider: t.Name, Err: errors.New("not checked: JANETCODE_OFFLINE is set")}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	keys, err := t.prov.ResolvedKeys()
	if err == nil && len(keys) == 0 {
		err = errors.New("no key")
	}
	var r Report
	if err == nil {
		r, err = t.get(ctx, c, t, keys[0])
	}
	r.Provider, r.Err = t.Name, err
	r.clean()
	return r
}

// clean drops control characters from the words a provider sent, which go
// to a terminal.
func (r *Report) clean() {
	plain := func(s string) string {
		return strings.Map(func(c rune) rune {
			if unicode.IsControl(c) {
				return -1
			}
			return c
		}, s)
	}
	r.Plan = plain(r.Plan)
	for i := range r.Balances {
		r.Balances[i].Currency, r.Balances[i].Amount = plain(r.Balances[i].Currency), plain(r.Balances[i].Amount)
	}
}

// FetchAll asks every target at once and keeps their order.
func (c *Client) FetchAll(ctx context.Context, targets []Target) []Report {
	out := make([]Report, len(targets))
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = c.Fetch(ctx, t)
		}()
	}
	wg.Wait()
	return out
}

// getJSON reads path on the target's own host into v.
func (c *Client) getJSON(ctx context.Context, t Target, path, key string, v any) error {
	at := url.URL{Scheme: "https", Host: t.base.Host, Path: path}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "janetcode")
	hc := &http.Client{
		Transport: c.Transport,
		// A redirect is never followed: the key stays where it was sent.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := hc.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("%s: %w", at.Host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered HTTP %d", at.Host, resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<18)).Decode(v); err != nil {
		return fmt.Errorf("%s: unreadable reply", at.Host)
	}
	return nil
}
