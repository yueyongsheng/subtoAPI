package conversation

import (
	"sync"
	"time"
)

// Pending tool rounds never reach PostgreSQL or object storage. Keep just an
// encrypted question and billing references, bounded independently of the FIFO.
const (
	maxChains     = 128
	maxLinks      = 8192
	chainLifetime = 2 * time.Hour
)

type chain struct {
	grant                       grant
	started                     time.Time
	thread, match, lastResponse string
	identified, cut             bool
	encrypted                   []byte
	requests                    []string
}

type chainCache struct {
	mu      sync.Mutex
	entries map[*chain]struct{}
	links   int
}

func (c *chainCache) forget(p *chain) {
	delete(c.entries, p)
	c.links -= len(p.requests)
}

func (c *chainCache) prune(policy *snapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for p := range c.entries {
		if policy == nil || policy.blocked != "" || policy.grants[p.grant.key] != p.grant || time.Since(p.started) >= chainLifetime {
			c.forget(p)
		}
	}
}

// Return only an unambiguous link within this account, key, grant generation,
// and client session. Never infer a match from elapsed time or last activity.
func (s *Service) join(a *candidate) ([]string, error) {
	if !a.continuation && a.status != "pending" {
		return []string{a.request}, nil
	}
	c := &s.chains
	c.prune(s.policy.Load())
	c.mu.Lock()
	defer c.mu.Unlock()
	var found *chain
	for p := range c.entries {
		if p.grant != a.grant || p.thread != a.thread {
			continue
		}
		if !a.continuation {
			if p.requests[0] == a.request || (a.identified && a.match == p.match) || (a.response != "" && a.response == p.lastResponse) {
				return nil, ErrDenied
			}
			continue
		}
		if (a.previous != "" && p.lastResponse == a.previous) || (a.previous == "" && a.match != "" && p.match == a.match) {
			if found != nil {
				return nil, ErrDenied
			}
			found = p
		}
	}
	if a.continuation && found == nil {
		return nil, ErrDenied
	}
	if found != nil {
		for _, id := range found.requests {
			if id == a.request {
				return nil, ErrDenied
			}
		}
	}
	if a.status == "pending" {
		if c.links >= maxLinks || (found == nil && len(c.entries) >= maxChains) {
			return nil, errQuota
		}
		if found == nil {
			if a.prompt == "" || a.ungrouped {
				return nil, ErrDenied
			}
			if c.entries == nil {
				c.entries = make(map[*chain]struct{})
			}
			found = &chain{grant: a.grant, started: a.started, thread: a.thread, match: a.match, identified: a.identified, cut: a.cut,
				encrypted: s.seal("pending/"+a.match, []byte(clip(redact(a.prompt), maxText)))}
			c.entries[found] = struct{}{}
		}
		found.requests = append(found.requests, a.request)
		found.lastResponse = a.response
		c.links++
		return nil, nil
	}
	c.forget(found)
	plain, err := s.open("pending/"+found.match, found.encrypted)
	if err != nil {
		return nil, err
	}
	a.prompt = string(plain)
	a.match, a.identified, a.started = found.match, found.identified, found.started
	if found.cut {
		a.status = "truncated"
	}
	return append(found.requests, a.request), nil
}
