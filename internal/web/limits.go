package web

import (
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Limiter is a fixed-window counter per key, in memory only: a restart simply forgets.
type Limiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	max     int
	now     func() time.Time
}

type bucket struct {
	count int
	start time.Time
	reset time.Time
}

func NewLimiter() *Limiter {
	return &Limiter{buckets: map[string]*bucket{}, max: 100_000, now: time.Now}
}

// Take returns 0 when allowed, otherwise the seconds until the window frees up.
func (l *Limiter) Take(key string, limit int, window time.Duration) int {
	return l.TakeAll([]string{key}, []int{limit}, window)
}

// TakeAll counts one request against every key, or against none: a client already over one limit
// adds no new keys, so rotating through fresh /64s inside a blocked /48 cannot flood the map.
func (l *Limiter) TakeAll(keys []string, limits []int, window time.Duration) int {
	return l.TakeAllN(keys, limits, window, 1)
}

// TakeAllN is TakeAll with a cost of n instead of one, so a rule can count bytes as well as requests.
func (l *Limiter) TakeAllN(keys []string, limits []int, window time.Duration, n int) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for i, k := range keys {
		if b := l.buckets[k]; b != nil && now.Before(b.reset) && b.count+n > limits[i] {
			s := int(b.reset.Sub(now).Seconds() + 0.999)
			if s < 1 {
				s = 1
			}
			return s
		}
	}
	if len(l.buckets) > l.max {
		l.evict(now)
	}
	for _, k := range keys {
		if b := l.buckets[k]; b != nil && now.Before(b.reset) {
			b.count += n
		} else {
			l.buckets[k] = &bucket{n, now, now.Add(window)}
		}
	}
	return 0
}

// Refund takes back n from keys counted by TakeAllN at charged, for a request that ended up storing
// nothing; a window that has rolled over since then was never charged and keeps its count.
func (l *Limiter) Refund(keys []string, n int, charged time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		if b := l.buckets[k]; b != nil && charged.Before(b.reset) && !charged.Before(b.start) {
			b.count = max(b.count-n, 0)
		}
	}
}

// evict drops finished windows; under a flood of distinct keys it also drops the half that ends
// soonest, so short windows go first and a flood cannot reset the daily ones.
func (l *Limiter) evict(now time.Time) {
	for k, b := range l.buckets {
		if !now.Before(b.reset) {
			delete(l.buckets, k)
		}
	}
	if len(l.buckets) <= l.max {
		return
	}
	type kv struct {
		k string
		t time.Time
	}
	all := make([]kv, 0, len(l.buckets))
	for k, b := range l.buckets {
		all = append(all, kv{k, b.reset})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].t.Before(all[j].t) })
	for _, e := range all[:len(all)/2] {
		delete(l.buckets, e.k)
	}
}

// Keys for one client: an IPv4 address, or an IPv6 /64 plus its /48, since one customer
// usually holds a whole /64 and could rotate addresses inside it.
func clientKeys(ip netip.Addr) []string {
	ip = ip.Unmap()
	if ip.Is4() {
		return []string{ip.String()}
	}
	p64, _ := ip.Prefix(64)
	p48, _ := ip.Prefix(48)
	return []string{p64.String(), p48.String()}
}

// ClientIP is the TCP peer, or the configured header when the peer is a trusted proxy.
type ClientIP struct {
	Trusted []netip.Prefix
	Header  string
}

func (c ClientIP) Of(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return netip.IPv4Unspecified()
	}
	peer = peer.Unmap()
	for _, p := range c.Trusted {
		if p.Contains(peer) {
			if v, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get(c.Header))); err == nil {
				return v.Unmap()
			}
			break
		}
	}
	return peer
}

// Slots caps uploads running at once, per client and across the server.
type Slots struct {
	mu        sync.Mutex
	per       map[string]int
	total     int
	perMax    int
	globalMax int
}

func NewSlots(perMax, globalMax int) *Slots {
	return &Slots{per: map[string]int{}, perMax: perMax, globalMax: globalMax}
}

// Acquire takes a slot for every key of the client (an IPv6 /48 gets twice the /64 share), or none.
func (s *Slots) Acquire(keys []string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.total >= s.globalMax {
		return false
	}
	for i, k := range keys {
		if s.per[k] >= s.perMax*(1+min(i, 1)) {
			return false
		}
	}
	s.total++
	for _, k := range keys {
		s.per[k]++
	}
	return true
}

func (s *Slots) Release(keys []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.total--
	for _, k := range keys {
		if s.per[k]--; s.per[k] <= 0 {
			delete(s.per, k)
		}
	}
}

type rule struct {
	name   string
	limit  int
	window time.Duration
}

// limited checks every rule for every key of the client; the /48 gets four times the /64 limit.
func (a *App) limited(w http.ResponseWriter, r *http.Request, rules ...rule) bool {
	return a.limitedN(w, r, 1, rules...)
}

// limitedN is limited with a cost of n per rule.
func (a *App) limitedN(w http.ResponseWriter, r *http.Request, n int, rules ...rule) bool {
	for _, ru := range rules {
		named, limits := a.ruleKeys(r, ru)
		if wait := a.Limits.TakeAllN(named, limits, ru.window, n); wait > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(wait))
			code := "rate_limited"
			if ru.window >= day {
				code = "rate_limited_daily"
			}
			writeErr(w, http.StatusTooManyRequests, code, nil)
			return true
		}
	}
	return false
}

// ruleKeys names the rule's counters for the client: its address or /64, and the /48 with four times the limit.
func (a *App) ruleKeys(r *http.Request, ru rule) ([]string, []int) {
	keys := clientKeys(a.IP.Of(r))
	named := make([]string, len(keys))
	limits := make([]int, len(keys))
	for i, k := range keys {
		named[i] = ru.name + "|" + k
		limits[i] = ru.limit
		if i == 1 {
			limits[i] *= 4
		}
	}
	return named, limits
}
