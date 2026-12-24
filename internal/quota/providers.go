package quota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// number reads a figure sent as a JSON number or as a string.
type number struct {
	v  float64
	ok bool
}

func (n *number) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if v, err := strconv.ParseFloat(s, 64); err == nil {
		*n = number{v, true}
	}
	return nil
}

func percent(v float64) float64 { return min(max(v, 0), 100) }

func rfc3339(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

// zai reads the Z.ai (and Zhipu) Coding Plan quota. "percentage" is what
// has been used. A pay-as-you-go key is answered with success false.
func zai(ctx context.Context, c *Client, t Target, key string) (Report, error) {
	var reply struct {
		Success bool   `json:"success"`
		Msg     string `json:"msg"`
		Data    struct {
			Level  string `json:"level"`
			Limits []struct {
				Type       string `json:"type"`
				Unit       int    `json:"unit"`
				Number     int    `json:"number"`
				Percentage number `json:"percentage"`
				Reset      int64  `json:"nextResetTime"` // milliseconds
			} `json:"limits"`
		} `json:"data"`
	}
	if err := c.getJSON(ctx, t, "/api/monitor/usage/quota/limit", key, &reply); err != nil {
		return Report{}, err
	}
	if !reply.Success {
		return Report{}, errors.New("no plan quota for this key")
	}
	r := Report{Plan: reply.Data.Level}
	for _, l := range reply.Data.Limits {
		if !l.Percentage.ok {
			continue
		}
		w := Window{Used: percent(l.Percentage.v)}
		switch {
		case l.Unit == 3:
			w.Name, w.Short = fmt.Sprintf("%d-hour", l.Number), fmt.Sprintf("%dh", l.Number)
		case l.Unit == 6:
			w.Name, w.Short = "weekly", "wk"
		case l.Unit == 5:
			w.Name, w.Short = "monthly", "mo"
		default:
			w.Name, w.Short = "quota", "quota"
		}
		// TIME_LIMIT counts web tool calls, not tokens.
		if l.Type == "TIME_LIMIT" {
			w.Name, w.Short = w.Name+" web tools", "web"
		}
		if l.Reset > 0 {
			w.Resets = time.UnixMilli(l.Reset)
		}
		r.Windows = append(r.Windows, w)
	}
	if len(r.Windows) == 0 {
		return r, errors.New("the reply named no limits")
	}
	return r, nil
}

type kimiRatio struct {
	Used  number `json:"used_ratio"`
	Reset string `json:"reset_time"`
}

type kimiCount struct {
	Limit     number `json:"limit"`
	Used      number `json:"used"`
	Remaining number `json:"remaining"`
	Reset     string `json:"resetTime"`
}

// window turns a count into a window; used is what was spent, taken from
// what remains when only that is sent.
func (k kimiCount) window(name, short string) (Window, bool) {
	used := k.Used
	if !used.ok && k.Remaining.ok {
		used = number{k.Limit.v - k.Remaining.v, true}
	}
	if !k.Limit.ok || k.Limit.v <= 0 || !used.ok {
		return Window{}, false
	}
	return Window{Name: name, Short: short, Used: percent(used.v / k.Limit.v * 100), Resets: rfc3339(k.Reset)}, true
}

// kimi reads Kimi Code's usage. The "usages" ratios are the finer figures;
// "limits" and "usage" (the weekly one) fill in what they leave out.
func kimi(ctx context.Context, c *Client, t Target, key string) (Report, error) {
	var reply struct {
		Usage  *kimiCount `json:"usage"`
		Limits []struct {
			Window struct {
				Duration int    `json:"duration"`
				Unit     string `json:"timeUnit"`
			} `json:"window"`
			Detail kimiCount `json:"detail"`
		} `json:"limits"`
		Usages map[string]kimiRatio `json:"usages"`
		Wallet json.RawMessage      `json:"boosterWallet"`
	}
	if err := c.getJSON(ctx, t, "/coding/v1/usages", key, &reply); err != nil {
		return Report{}, err
	}
	var r Report
	have := map[string]bool{}
	add := func(w Window) {
		if !have[w.Name] {
			have[w.Name] = true
			r.Windows = append(r.Windows, w)
		}
	}
	ratio := func(field, name, short string) {
		if u, ok := reply.Usages[field]; ok && u.Used.ok {
			add(Window{Name: name, Short: short, Used: percent(u.Used.v * 100), Resets: rfc3339(u.Reset)})
		}
	}
	listed := func(minutes int) {
		for _, l := range reply.Limits {
			m := l.Window.Duration
			switch {
			case strings.HasSuffix(l.Window.Unit, "HOUR"):
				m *= 60
			case strings.HasSuffix(l.Window.Unit, "DAY"):
				m *= 24 * 60
			}
			name, short := fmt.Sprintf("%d-hour", m/60), fmt.Sprintf("%dh", m/60)
			if m == 7*24*60 {
				name, short = "weekly", "wk"
			}
			if m >= 60 && (minutes == 0 || m == minutes) {
				if w, ok := l.Detail.window(name, short); ok {
					add(w)
				}
			}
		}
	}
	ratio("limit_5h", "5-hour", "5h")
	listed(5 * 60)
	ratio("limit_7d", "weekly", "wk")
	if reply.Usage != nil {
		if w, ok := reply.Usage.window("weekly", "wk"); ok {
			add(w)
		}
	}
	listed(0)
	ratio("limit_month_total", "monthly", "mo")
	// The code share of the month is worth a line only when it differs.
	if reply.Usages["limit_month_code"].Used.v != reply.Usages["limit_month_total"].Used.v {
		ratio("limit_month_code", "monthly code", "code")
	}
	if b, ok := boosterBalance(reply.Wallet); ok {
		r.Balances = append(r.Balances, b)
	}
	if len(r.Windows) == 0 {
		return r, errors.New("the reply named no limits")
	}
	return r, nil
}

// boosterBalance is Kimi's bought extra usage, in millionths of a cent.
func boosterBalance(raw json.RawMessage) (Balance, bool) {
	var w struct {
		Balance struct {
			Type   string `json:"type"`
			Amount number `json:"amount"`
			Left   number `json:"amountLeft"`
		} `json:"balance"`
		Limit struct {
			Currency string `json:"currency"`
		} `json:"monthlyChargeLimit"`
	}
	if json.Unmarshal(raw, &w) != nil || w.Balance.Type != "BOOSTER" || w.Balance.Amount.v <= 0 {
		return Balance{}, false
	}
	currency := w.Limit.Currency
	if currency == "" {
		currency = "USD"
	}
	return Balance{Label: "extra usage", Currency: currency, Amount: fmt.Sprintf("%.2f", w.Balance.Left.v/1e8)}, true
}

// deepseek reads the prepaid balance, one per currency.
func deepseek(ctx context.Context, c *Client, t Target, key string) (Report, error) {
	var reply struct {
		Available *bool `json:"is_available"`
		Infos     []struct {
			Currency string `json:"currency"`
			Total    string `json:"total_balance"`
		} `json:"balance_infos"`
	}
	if err := c.getJSON(ctx, t, "/user/balance", key, &reply); err != nil {
		return Report{}, err
	}
	r := Report{Exhausted: reply.Available != nil && !*reply.Available}
	for _, i := range reply.Infos {
		r.Balances = append(r.Balances, Balance{Currency: i.Currency, Amount: i.Total})
	}
	if len(r.Balances) == 0 {
		return r, errors.New("the reply named no balance")
	}
	return r, nil
}

// openRouter reads the key's own limit and, for a key allowed to see them,
// the account's credits.
func openRouter(ctx context.Context, c *Client, t Target, key string) (Report, error) {
	var k struct {
		Data struct {
			Limit     *float64 `json:"limit"`
			Remaining *float64 `json:"limit_remaining"`
			Daily     float64  `json:"usage_daily"`
			Weekly    float64  `json:"usage_weekly"`
			Monthly   float64  `json:"usage_monthly"`
		} `json:"data"`
	}
	if err := c.getJSON(ctx, t, "/api/v1/key", key, &k); err != nil {
		return Report{}, err
	}
	var r Report
	d := k.Data
	if d.Limit != nil && d.Remaining != nil && *d.Limit > 0 {
		r.Windows = append(r.Windows, Window{Name: "key limit", Short: "key", Used: percent((*d.Limit - *d.Remaining) / *d.Limit * 100)})
	}
	var credits struct {
		Data struct {
			Total *float64 `json:"total_credits"`
			Used  float64  `json:"total_usage"`
		} `json:"data"`
	}
	// Refused for an ordinary key on some accounts: then only the key's
	// own figures show.
	if c.getJSON(ctx, t, "/api/v1/credits", key, &credits) == nil && credits.Data.Total != nil {
		left := *credits.Data.Total - credits.Data.Used
		r.Balances = append(r.Balances, Balance{Currency: "USD", Amount: fmt.Sprintf("%.2f", left)})
		r.Exhausted = left <= 0 && *credits.Data.Total > 0
	}
	r.Notes = append(r.Notes, fmt.Sprintf("this key spent $%.2f today, $%.2f this week, $%.2f this month", d.Daily, d.Weekly, d.Monthly))
	return r, nil
}
