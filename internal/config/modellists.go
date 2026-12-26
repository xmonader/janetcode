package config

import (
	"sync"
	"time"
)

// listedFresh is how long a provider's model list answers for it before
// it is asked again; listedRetry is how long a provider that could not
// be listed is left alone.
const (
	listedFresh = 10 * time.Minute
	listedRetry = time.Minute
)

// ModelLists holds what each provider last said it serves. The model
// pickers fill it and name resolution reads it, so a list is not fetched
// twice. A nil *ModelLists holds nothing and remembers nothing.
type ModelLists struct {
	mu sync.Mutex
	by map[string]listed
	// fetch is held while lists are being asked for, so several
	// subagents started at once ask each provider one time.
	fetch sync.Mutex
}

type listed struct {
	ids []string
	at  time.Time
}

// Put records a provider's list; an empty one records that asking gave
// nothing, without forgetting the ids an earlier answer gave.
func (l *ModelLists) Put(provider string, ids []string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.by == nil {
		l.by = map[string]listed{}
	}
	if len(ids) == 0 {
		ids = l.by[provider].ids
	}
	l.by[provider] = listed{ids: ids, at: time.Now()}
}

// get returns a provider's ids, and whether it needs no asking now.
func (l *ModelLists) get(provider string) (ids []string, fresh bool) {
	if l == nil {
		return nil, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.by[provider]
	if !ok {
		return nil, false
	}
	keep := listedFresh
	if len(e.ids) == 0 {
		keep = listedRetry
	}
	return e.ids, time.Since(e.at) < keep
}
