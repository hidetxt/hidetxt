package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hidetxt/hidetxt/internal/store"
)

type env struct {
	t   *testing.T
	app *App
	h   http.Handler
	log *bytes.Buffer
}

func newEnv(t *testing.T) *env {
	s, err := store.Open(t.TempDir(), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	buf := &bytes.Buffer{}
	a := New(s, log.New(buf, "", 0))
	a.Version = "test"
	return &env{t, a, a.Handler(), buf}
}

func enc(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func rnd(n int) []byte { b := make([]byte, n); rand.Read(b); return b }

func (e *env) req(from string) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = net.JoinHostPort(from, "4000")
	return r
}

func (e *env) do(method, path string, body any, from string) *httptest.ResponseRecorder {
	var r io.Reader
	switch v := body.(type) {
	case nil:
	case string:
		r = strings.NewReader(v)
	default:
		j, _ := json.Marshal(v)
		r = bytes.NewReader(j)
	}
	req := httptest.NewRequest(method, path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if from == "" {
		from = "198.51.100.7"
	}
	req.RemoteAddr = net.JoinHostPort(from, "4000")
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	return w
}

type note struct {
	ID, Manage string
	read, auth []byte
}

func (e *env) create(views int, pass bool) note {
	read := rnd(32)
	body := map[string]any{"ct": enc(rnd(500)), "iv": enc(rnd(12)), "read": enc(read), "views": views, "expiresIn": 3600}
	var auth []byte
	if pass {
		auth = rnd(32)
		body["salt"], body["auth"], body["kdf"] = enc(rnd(16)), enc(auth), 600000
	}
	w := e.do("POST", "/api/v1/notes", body, "")
	if w.Code != 201 {
		e.t.Fatalf("create %d %s", w.Code, w.Body)
	}
	var n note
	json.Unmarshal(w.Body.Bytes(), &n)
	n.read, n.auth = read, auth
	return n
}

func TestOneAnswerForEveryMiss(t *testing.T) {
	e := newEnv(t)
	n := e.create(1, false)
	gone := e.create(1, false)
	e.do("POST", "/api/v1/notes/"+gone.ID+"/open", map[string]any{"read": enc(gone.read)}, "")
	unknown := "AAAAAAAAAAAAAAAAAAAAAA"
	cases := map[string]*httptest.ResponseRecorder{
		"meta unknown":    e.do("POST", "/api/v1/notes/"+unknown+"/meta", map[string]any{"read": enc(n.read)}, ""),
		"meta wrong":      e.do("POST", "/api/v1/notes/"+n.ID+"/meta", map[string]any{"read": enc(rnd(32))}, ""),
		"meta no read":    e.do("POST", "/api/v1/notes/"+n.ID+"/meta", map[string]any{}, ""),
		"open unknown":    e.do("POST", "/api/v1/notes/"+unknown+"/open", map[string]any{"read": enc(n.read)}, ""),
		"open wrong":      e.do("POST", "/api/v1/notes/"+n.ID+"/open", map[string]any{"read": enc(rnd(32))}, ""),
		"open gone":       e.do("POST", "/api/v1/notes/"+gone.ID+"/open", map[string]any{"read": enc(gone.read)}, ""),
		"open bad id":     e.do("POST", "/api/v1/notes/x/open", map[string]any{"read": enc(n.read)}, ""),
		"status wrong":    e.do("POST", "/api/v1/notes/"+n.ID+"/status", map[string]any{"token": enc(rnd(24))}, ""),
		"status short":    e.do("POST", "/api/v1/notes/"+n.ID+"/status", map[string]any{"token": "x"}, ""),
		"status unknown":  e.do("POST", "/api/v1/notes/"+unknown+"/status", map[string]any{"token": n.Manage}, ""),
		"destroy wrong":   e.do("POST", "/api/v1/notes/"+n.ID+"/destroy", map[string]any{"token": enc(rnd(24))}, ""),
		"unknown route":   e.do("GET", "/api/v1/notes/"+n.ID, nil, ""),
		"no pages served": e.do("GET", "/n/"+n.ID, nil, ""),
	}
	ref := cases["open unknown"]
	for name, w := range cases {
		if w.Code != 404 || w.Body.String() != ref.Body.String() || fmt.Sprint(w.Header()) != fmt.Sprint(ref.Header()) {
			t.Errorf("%s: %d %q %v", name, w.Code, w.Body, w.Header())
		}
		if strings.Contains(w.Body.String(), n.ID) {
			t.Errorf("%s echoes the id", name)
		}
	}
	// none of that used the view
	if w := e.do("POST", "/api/v1/notes/"+n.ID+"/open", map[string]any{"read": enc(n.read)}, ""); w.Code != 200 {
		t.Fatalf("real open %d", w.Code)
	}
}

func TestMetaAndOpenFlow(t *testing.T) {
	e := newEnv(t)
	n := e.create(2, true)
	w := e.do("POST", "/api/v1/notes/"+n.ID+"/meta", map[string]any{"read": enc(n.read)}, "")
	var m map[string]any
	json.Unmarshal(w.Body.Bytes(), &m)
	if w.Code != 200 || m["hasPassword"] != true || m["kdf"] != float64(600000) || m["viewsLeft"] != float64(2) {
		t.Fatalf("meta %d %s", w.Code, w.Body)
	}
	if w := e.do("POST", "/api/v1/notes/"+n.ID+"/open", map[string]any{"read": enc(n.read)}, ""); w.Code != 400 || !strings.Contains(w.Body.String(), "auth_required") {
		t.Fatalf("no auth %d %s", w.Code, w.Body)
	}
	if w := e.do("POST", "/api/v1/notes/"+n.ID+"/open", map[string]any{"read": enc(n.read), "auth": enc(rnd(32))}, ""); w.Code != 403 || !strings.Contains(w.Body.String(), `"attemptsLeft":4`) {
		t.Fatalf("wrong pass %d %s", w.Code, w.Body)
	}
	if w := e.do("POST", "/api/v1/notes/"+n.ID+"/open", map[string]any{"read": enc(n.read), "auth": enc(n.auth)}, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"viewsLeft":1`) {
		t.Fatalf("open %d %s", w.Code, w.Body)
	}
	w = e.do("POST", "/api/v1/notes/"+n.ID+"/status", map[string]any{"token": n.Manage}, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"partially_read"`) || !strings.Contains(w.Body.String(), `"reads":null`) {
		t.Fatalf("status %d %s", w.Code, w.Body)
	}
	if w := e.do("POST", "/api/v1/notes/"+n.ID+"/destroy", map[string]any{"token": n.Manage}, ""); w.Code != 200 {
		t.Fatalf("destroy %d", w.Code)
	}
	if e.log.Len() != 0 {
		t.Fatalf("app logged: %q", e.log)
	}
}

func TestBadInput(t *testing.T) {
	e := newEnv(t)
	good := map[string]any{"ct": enc(rnd(500)), "iv": enc(rnd(12)), "read": enc(rnd(32)), "views": 1, "expiresIn": 3600}
	with := func(k string, v any) map[string]any {
		m := map[string]any{}
		for a, b := range good {
			m[a] = b
		}
		if v == nil {
			delete(m, k)
		} else {
			m[k] = v
		}
		return m
	}
	for name, c := range map[string]struct {
		body any
		code int
	}{
		"not json":     {"{", 400},
		"two objects":  {"{}{}", 400},
		"unknown key":  {with("x", 1), 400},
		"padded b64":   {with("iv", base64.URLEncoding.EncodeToString(rnd(11))), 400},
		"std b64":      {with("ct", "a+b/"), 400},
		"views 101":    {with("views", 101), 400},
		"low kdf":      {with("kdf", 100000), 400},
		"no read":      {with("read", nil), 400},
		"ct too long":  {with("ct", strings.Repeat("A", maxCTChars+4)), 413},
		"body too big": {`{"ct":"` + strings.Repeat("A", maxCreate) + `"}`, 413},
	} {
		if w := e.do("POST", "/api/v1/notes", c.body, ""); w.Code != c.code {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	big := `{"read":"` + strings.Repeat("A", maxSmall) + `"}`
	if w := e.do("POST", "/api/v1/notes/AAAAAAAAAAAAAAAAAAAAAA/open", big, ""); w.Code != 413 {
		t.Errorf("small endpoint took %d", w.Code)
	}
}

func TestRateLimits(t *testing.T) {
	e := newEnv(t)
	n := e.create(10, false)
	body := map[string]any{"read": enc(rnd(32))}
	for i := 0; i < 30; i++ {
		e.do("POST", "/api/v1/notes/"+n.ID+"/meta", body, "203.0.113.5")
	}
	w := e.do("POST", "/api/v1/notes/"+n.ID+"/open", body, "203.0.113.5")
	if w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("31st: %d", w.Code)
	}
	if w := e.do("POST", "/api/v1/notes/"+n.ID+"/meta", body, "203.0.113.6"); w.Code != 404 {
		t.Fatalf("other client %d", w.Code)
	}
	// one /64: rotating the low bits does not help
	for i := 0; i < 30; i++ {
		e.do("POST", "/api/v1/notes/"+n.ID+"/meta", body, fmt.Sprintf("2001:db8:1:2::%x", i+1))
	}
	if w := e.do("POST", "/api/v1/notes/"+n.ID+"/meta", body, "2001:db8:1:2::ffff"); w.Code != 429 {
		t.Fatalf("same /64: %d", w.Code)
	}
	// many /64s inside one /48 hit the /48 limit
	got429 := false
	for i := 0; i < 130; i++ {
		if e.do("POST", "/api/v1/notes/"+n.ID+"/meta", body, fmt.Sprintf("2001:db8:9:%x::1", i)).Code == 429 {
			got429 = true
		}
	}
	if !got429 {
		t.Fatal("/48 never limited")
	}
}

func TestClientIPHeaderOnlyFromTrustedPeer(t *testing.T) {
	c := ClientIP{Header: "X-Real-IP", Trusted: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}}
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Real-IP", "192.0.2.9")
	req.RemoteAddr = "198.51.100.1:5000"
	if got := c.Of(req).String(); got != "198.51.100.1" {
		t.Fatalf("untrusted peer: %s", got)
	}
	req.RemoteAddr = "127.0.0.1:5000"
	if got := c.Of(req).String(); got != "192.0.2.9" {
		t.Fatalf("trusted peer: %s", got)
	}
}

func TestHeaders(t *testing.T) {
	e := newEnv(t)
	e.app.FrameAncestors = "https://hidetxt.com"
	e.app.Pages = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "page") })
	e.h = e.app.Handler()
	for _, p := range []string{"/", "/new", "/n/x", "/s/x", "/health", "/nope"} {
		w := e.do("GET", p, nil, "")
		csp := w.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "script-src 'self';") || strings.Contains(csp, "unsafe") || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %q", p, csp)
		}
		composer := p == "/" || p == "/new"
		framed := strings.Contains(csp, "frame-ancestors https://hidetxt.com")
		if framed != composer || (w.Header().Get("X-Frame-Options") == "") != composer {
			t.Errorf("%s framing: %q %q", p, csp, w.Header().Get("X-Frame-Options"))
		}
	}
	// one host for the site and the app: the composer may be framed by its own origin only
	e.app.FrameAncestors = "self"
	e.h = e.app.Handler()
	for p, want := range map[string]string{"/": "frame-ancestors 'self'", "/new": "frame-ancestors 'self'", "/n/x": "frame-ancestors 'none'", "/s/x": "frame-ancestors 'none'"} {
		w := e.do("GET", p, nil, "")
		if csp := w.Header().Get("Content-Security-Policy"); !strings.HasSuffix(csp, want) || (w.Header().Get("X-Frame-Options") == "") != strings.HasSuffix(want, "'self'") {
			t.Errorf("self %s: %q %q", p, csp, w.Header().Get("X-Frame-Options"))
		}
	}
}

func TestUploadSlots(t *testing.T) {
	s := NewSlots(3, 8)
	a := []string{"a"}
	for i := 0; i < 3; i++ {
		if !s.Acquire(a) {
			t.Fatal("first three")
		}
	}
	if s.Acquire(a) {
		t.Fatal("4th for one client")
	}
	// an IPv6 /48 gets twice the /64 share, so fresh /64s inside it stop at six
	got := 0
	for i := 0; i < 10; i++ {
		if s.Acquire([]string{fmt.Sprintf("2001:db8:1:%x::/64", i), "2001:db8:1::/48"}) {
			got++
		}
	}
	if got != 5 {
		t.Fatalf("/48 got %d slots (global cap 8, 3 taken)", got)
	}
	s.Release(a)
	if !s.Acquire([]string{"c"}) || s.Acquire([]string{"d"}) {
		t.Fatal("released slot or global cap")
	}
}

// Fresh /64s inside a blocked /48 add no keys, and flooding the map does not lift a running limit.
func TestLimiterFloodFromOnePrefix(t *testing.T) {
	l := NewLimiter()
	l.max = 1000
	victim := []string{"x|2001:db8:1:1::/64", "x|2001:db8:1::/48"}
	for i := 0; i < 30; i++ {
		l.TakeAll(victim, []int{30, 120}, time.Minute)
	}
	if l.TakeAll(victim, []int{30, 120}, time.Minute) == 0 {
		t.Fatal("31st request allowed")
	}
	for i := 0; i < 5000; i++ {
		l.TakeAll([]string{fmt.Sprintf("x|2001:db8:1:%x::/64", i+2), "x|2001:db8:1::/48"}, []int{30, 120}, time.Minute)
	}
	if n := len(l.buckets); n > 200 {
		t.Fatalf("a blocked /48 grew the map to %d keys", n)
	}
	if l.TakeAll(victim, []int{30, 120}, time.Minute) == 0 {
		t.Fatal("the flood reset the limit")
	}
}

// A client that stops sending mid-body is cut off by the read timeout instead of holding memory.
func TestStalledUploadIsCut(t *testing.T) {
	defer func(g time.Duration) { minBodyGrace = g }(minBodyGrace)
	minBodyGrace = 300 * time.Millisecond
	e := newEnv(t)
	srv := e.app.Server("127.0.0.1:0")
	srv.ReadTimeout = 300 * time.Millisecond
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	go srv.Serve(ln)
	defer srv.Close()
	c, _ := net.Dial("tcp", ln.Addr().String())
	defer c.Close()
	fmt.Fprintf(c, "POST /api/v1/notes HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nContent-Length: 400000\r\n\r\n{\"ct\":\"AAAA")
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	start := time.Now()
	resp, _ := io.ReadAll(c)
	if time.Since(start) > 2*time.Second {
		t.Fatal("connection still open")
	}
	if strings.Contains(string(resp), " 201 ") {
		t.Fatal("stalled upload stored")
	}
}

// A sender that trickles the body below the minimum rate is cut off long before the server's read timeout.
func TestTricklingUploadIsCut(t *testing.T) {
	defer func(g time.Duration) { minBodyGrace = g }(minBodyGrace)
	minBodyGrace = 300 * time.Millisecond
	e := newEnv(t)
	srv := e.app.Server("127.0.0.1:0")
	srv.ReadTimeout = time.Minute
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	go srv.Serve(ln)
	defer srv.Close()
	c, _ := net.Dial("tcp", ln.Addr().String())
	defer c.Close()
	fmt.Fprintf(c, "POST /api/v1/notes HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nContent-Length: 400000\r\n\r\n{\"ct\":\"")
	start := time.Now()
	cut := false
	for time.Since(start) < 4*time.Second {
		if _, err := c.Write([]byte("A")); err != nil {
			cut = true
			break
		}
		c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		if n, err := c.Read(make([]byte, 512)); n > 0 || (err != nil && !errors.Is(err, os.ErrDeadlineExceeded)) {
			cut = true
			break
		}
	}
	if !cut {
		t.Fatal("trickling upload still held after 4 s")
	}
}

func TestDailyBytesPerClient(t *testing.T) {
	e := newEnv(t)
	clock := time.Now()
	e.app.Limits.now = func() time.Time { return clock }
	post := func(from string) int {
		clock = clock.Add(61 * time.Second) // past the per-minute limit, well inside the day
		body := map[string]any{"ct": enc(rnd(300_000)), "iv": enc(rnd(12)), "read": enc(rnd(32)), "views": 1, "expiresIn": 3600}
		return e.do("POST", "/api/v1/notes", body, from).Code
	}
	// notes the store refuses cost nothing
	for i := 0; i < 40; i++ {
		clock = clock.Add(61 * time.Second)
		bad := map[string]any{"ct": enc(rnd(300_000)), "iv": enc(rnd(12)), "read": enc(rnd(32)), "views": 101, "expiresIn": 3600}
		if c := e.do("POST", "/api/v1/notes", bad, "203.0.113.9").Code; c != 400 {
			t.Fatalf("invalid note %d", c)
		}
	}
	n := 0
	for ; n < 40 && post("203.0.113.9") == 201; n++ {
	}
	if n != dailyBytes/300_000 {
		t.Fatalf("stored %d notes of 300 KB, want %d", n, dailyBytes/300_000)
	}
	if c := post("203.0.113.10"); c != 201 {
		t.Fatalf("other client %d", c)
	}
	clock = clock.Add(day)
	if c := post("203.0.113.9"); c != 201 {
		t.Fatalf("next day %d", c)
	}
}

func TestHungUpCreateStillCounts(t *testing.T) {
	e := newEnv(t)
	body, _ := json.Marshal(map[string]any{"ct": enc(rnd(1000)), "iv": enc(rnd(12)), "read": enc(rnd(32)), "views": 1, "expiresIn": 3600})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest("POST", "/api/v1/notes", bytes.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "203.0.113.20:4000"
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	if w.Code != 201 {
		t.Fatalf("create with a gone client: %d %s", w.Code, w.Body)
	}
	named, _ := e.app.ruleKeys(req, rule{"create-bytes", dailyBytes, day})
	if b := e.app.Limits.buckets[named[0]]; b == nil || b.count != 1000 {
		t.Fatalf("budget not charged: %+v", b)
	}
}

func TestDailyLimitSaysSo(t *testing.T) {
	e := newEnv(t)
	clock := time.Now()
	e.app.Limits.now = func() time.Time { return clock }
	var last *httptest.ResponseRecorder
	for i := 0; i < 101; i++ {
		clock = clock.Add(61 * time.Second)
		last = e.do("POST", "/api/v1/notes", map[string]any{"ct": enc(rnd(100)), "iv": enc(rnd(12)), "read": enc(rnd(32)), "views": 1, "expiresIn": 3600}, "203.0.113.30")
	}
	if last.Code != 429 || !strings.Contains(last.Body.String(), "rate_limited_daily") {
		t.Fatalf("101st note: %d %s", last.Code, last.Body)
	}
	for i := 0; i < 10; i++ {
		last = e.do("POST", "/api/v1/notes", map[string]any{"ct": enc(rnd(100)), "iv": enc(rnd(12)), "read": enc(rnd(32)), "views": 1, "expiresIn": 3600}, "203.0.113.31")
	}
	if w := e.do("POST", "/api/v1/notes", map[string]any{}, "203.0.113.31"); w.Code != 429 || strings.Contains(w.Body.String(), "daily") {
		t.Fatalf("per-minute limit: %d %s", w.Code, w.Body)
	}
}

func TestRefundStaysInItsWindow(t *testing.T) {
	l := NewLimiter()
	clock := time.Now()
	l.now = func() time.Time { return clock }
	keys := []string{"k"}
	l.TakeAllN(keys, []int{100}, time.Hour, 60)
	charged := clock
	clock = clock.Add(2 * time.Hour)
	l.TakeAllN(keys, []int{100}, time.Hour, 50)
	l.Refund(keys, 60, charged)
	if l.buckets["k"].count != 50 {
		t.Fatalf("refund reached a newer window: %d", l.buckets["k"].count)
	}
	l.Refund(keys, 50, clock)
	if l.buckets["k"].count != 0 {
		t.Fatalf("refund in its own window: %d", l.buckets["k"].count)
	}
}

// Another site can make its visitors post text/plain or a form without a preflight; only JSON is taken, and never cross-site.
func TestJSONOnly(t *testing.T) {
	e := newEnv(t)
	body := `{"ct":"` + enc(rnd(100)) + `","iv":"` + enc(rnd(12)) + `","read":"` + enc(rnd(32)) + `","views":1,"expiresIn":3600}`
	for _, c := range []struct {
		ctype, site string
		want        int
	}{
		{"text/plain", "", 415},
		{"application/x-www-form-urlencoded", "cross-site", 415},
		{"", "", 415},
		{"application/json", "cross-site", 403},
		{"application/json; charset=utf-8", "same-origin", 201},
		{"application/json", "", 201},
	} {
		req := httptest.NewRequest("POST", "/api/v1/notes", strings.NewReader(body))
		if c.ctype != "" {
			req.Header.Set("Content-Type", c.ctype)
		}
		if c.site != "" {
			req.Header.Set("Sec-Fetch-Site", c.site)
		}
		req.RemoteAddr = "203.0.113.30:4000"
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, req)
		if w.Code != c.want {
			t.Errorf("%q %q: %d %s, want %d", c.ctype, c.site, w.Code, w.Body, c.want)
		}
	}
	if n := e.app.Store.Live(); n != 200 {
		t.Fatalf("stored %d bytes, want the two accepted notes only", n)
	}
}

// Notes live up to 30 days, so a client also has a budget for that span, not only for one day.
func TestMonthBytesPerClient(t *testing.T) {
	e := newEnv(t)
	clock := time.Now()
	e.app.Limits.now = func() time.Time { return clock }
	post := func() int {
		clock = clock.Add(61 * time.Second)
		body := map[string]any{"ct": enc(rnd(300_000)), "iv": enc(rnd(12)), "read": enc(rnd(32)), "views": 1, "expiresIn": 3600}
		return e.do("POST", "/api/v1/notes", body, "203.0.113.40").Code
	}
	n := 0
	dayKeys, _ := e.app.ruleKeys(e.req("203.0.113.40"), rule{"create-bytes", dailyBytes, day})
	for d := 0; d < 5; d++ {
		today := 0
		for i := 0; i < 20 && post() == 201; i++ {
			n++
			today++
		}
		// a refusal by the month rule leaves the day rule uncharged
		if b := e.app.Limits.buckets[dayKeys[0]]; today > 0 && b.count != today*300_000 {
			t.Fatalf("day %d: day budget %d after %d notes", d, b.count, today)
		}
		clock = clock.Add(day)
	}
	if n != monthBytes/300_000 {
		t.Fatalf("stored %d notes of 300 KB in 5 days, want %d", n, monthBytes/300_000)
	}
	// the refusal says month, and Retry-After waits for the month window, not for the day one
	clock = clock.Add(61 * time.Second)
	body := map[string]any{"ct": enc(rnd(300_000)), "iv": enc(rnd(12)), "read": enc(rnd(32)), "views": 1, "expiresIn": 3600}
	w := e.do("POST", "/api/v1/notes", body, "203.0.113.40")
	if !strings.Contains(w.Body.String(), "rate_limited_monthly") {
		t.Fatalf("month refusal: %d %s", w.Code, w.Body)
	}
	if ra, _ := strconv.Atoi(w.Header().Get("Retry-After")); ra < int(day.Seconds()) {
		t.Fatalf("Retry-After %d s, want the month window", ra)
	}
	clock = clock.Add(month)
	if c := post(); c != 201 {
		t.Fatalf("after 30 days %d", c)
	}
}

// A small request that stalls is cut after smallBody, not after the server-wide read timeout.
func TestStalledSmallRequestIsCut(t *testing.T) {
	defer func(d time.Duration) { smallBody = d }(smallBody)
	smallBody = 300 * time.Millisecond
	e := newEnv(t)
	srv := e.app.Server("127.0.0.1:0")
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	go srv.Serve(ln)
	defer srv.Close()
	c, _ := net.Dial("tcp", ln.Addr().String())
	defer c.Close()
	fmt.Fprintf(c, "POST /api/v1/notes/AAAAAAAAAAAAAAAAAAAAAA/meta HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nContent-Length: 200\r\n\r\n{\"read\":\"")
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	start := time.Now()
	io.ReadAll(c)
	if time.Since(start) > 2*time.Second {
		t.Fatalf("small request held %v", time.Since(start))
	}
}

// Posts the API refuses for their type or origin do not use up the client's create allowance.
func TestRefusedPostsCostNothing(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 15; i++ {
		req := httptest.NewRequest("POST", "/api/v1/notes", strings.NewReader("x"))
		req.Header.Set("Content-Type", "text/plain")
		req.RemoteAddr = "203.0.113.50:4000"
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, req)
		if w.Code != 415 {
			t.Fatalf("text/plain: %d", w.Code)
		}
	}
	body := map[string]any{"ct": enc(rnd(100)), "iv": enc(rnd(12)), "read": enc(rnd(32)), "views": 1, "expiresIn": 3600}
	if c := e.do("POST", "/api/v1/notes", body, "203.0.113.50").Code; c != 201 {
		t.Fatalf("create after refused posts: %d", c)
	}
}

// The small-call deadline holds even when the handler answers before reading the body (here: a malformed id).
func TestStalledSmallRequestWithBadIDIsCut(t *testing.T) {
	defer func(d time.Duration) { smallBody = d }(smallBody)
	smallBody = 300 * time.Millisecond
	e := newEnv(t)
	srv := e.app.Server("127.0.0.1:0")
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	go srv.Serve(ln)
	defer srv.Close()
	c, _ := net.Dial("tcp", ln.Addr().String())
	defer c.Close()
	fmt.Fprintf(c, "POST /api/v1/notes/bad/meta HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nContent-Length: 200\r\n\r\n{")
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	start := time.Now()
	io.ReadAll(c)
	if time.Since(start) > 2*time.Second {
		t.Fatalf("connection held %v", time.Since(start))
	}
}
