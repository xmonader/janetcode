package cron

import "strings"

// An isolated job's firings each run in a fresh subagent instead of as a
// turn of the session, so a firing does not re-send the conversation. The
// scheduler only carries the flag; the front end runs the job.

// Isolated reports whether job id runs isolated.
func (c *Cron) Isolated(id string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.jobs[id]
	return e != nil && e.Isolated
}

// Begin claims job id for one isolated firing. It is false while the
// firing before is still running; End releases the claim.
func (c *Cron) Begin(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.busy[id] {
		return false
	}
	if c.busy == nil {
		c.busy = map[string]bool{}
	}
	c.busy[id] = true
	return true
}

// End is the end of the firing Begin claimed.
func (c *Cron) End(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.busy, id)
}

// CutFlags reads the leading --observe and --isolated flags off `/loop`
// arguments, in either order.
func CutFlags(arg string) (rest string, observe, isolated bool) {
	rest = arg
	for {
		if r, ok := CutObserve(rest); ok {
			rest, observe = r, true
		} else if r, ok := strings.CutPrefix(strings.TrimSpace(rest), "--isolated "); ok {
			rest, isolated = strings.TrimSpace(r), true
		} else {
			return rest, observe, isolated
		}
	}
}
