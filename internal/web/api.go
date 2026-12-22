package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"
	"time"

	"github.com/hidetxt/hidetxt/internal/store"
)

const (
	// 100 000 characters of text as UTF-8 JSON, encrypted and base64url-encoded, with headroom
	maxCTChars = 420_000
	maxCreate  = maxCTChars + 8<<10
	dailyBytes = 4 << 20
	// notes live up to 30 days, so the month budget decides how many addresses fill the cap: a note from late in one
	// window outlives it, so one client holds at most twice this at once (2 GB needs about 170 addresses)
	monthBytes  = 6 << 20
	month       = 30 * day
	maxSmall    = 4 << 10
	minute      = time.Minute
	day         = 24 * time.Hour
	opTimeout   = 10 * time.Second
	uploadSlots = 3
)

var (
	idRE     = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)
	manageRE = regexp.MustCompile(`^[A-Za-z0-9_-]{32}$`)
)

// b64 is base64url without padding on the wire, the form the browser code uses.
type b64 []byte

func (b b64) MarshalJSON() ([]byte, error) {
	return json.Marshal(base64.RawURLEncoding.EncodeToString(b))
}

func (b *b64) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	v, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil || len(v) == 0 {
		return errors.New("bad base64")
	}
	*b = v
	return nil
}

type errBody struct {
	Error        string `json:"error"`
	AttemptsLeft *int   `json:"attemptsLeft,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code string, left *int) {
	writeJSON(w, status, errBody{code, left})
}

func notFound(w http.ResponseWriter) { writeErr(w, http.StatusNotFound, "not_found", nil) }

// decode reads a JSON object of at most max bytes into v. It answers the error itself.
const minBodyRate = 32 << 10 // bytes per second a note upload must keep up

// smallBody is how long a small request may take to arrive; a var so tests can shorten it.
var smallBody = 5 * time.Second

// minBodyGrace is the head start before the rate applies; a var so tests can shorten it.
var minBodyGrace = 3 * time.Second

// paced moves the read deadline along with the bytes received: every chunk has to arrive at the minimum rate.
func paced(w http.ResponseWriter, body io.ReadCloser) io.ReadCloser {
	return &pacedBody{ReadCloser: body, rc: http.NewResponseController(w), start: time.Now()}
}

type pacedBody struct {
	io.ReadCloser
	rc    *http.ResponseController
	start time.Time
	n     int64
}

func (p *pacedBody) Read(b []byte) (int, error) {
	due := p.start.Add(minBodyGrace + time.Duration(p.n+int64(len(b)))*time.Second/minBodyRate)
	_ = p.rc.SetReadDeadline(due)
	k, err := p.ReadCloser.Read(b)
	p.n += int64(k)
	return k, err
}

// jsonOnly answers itself unless the request is JSON and not from another site. It runs before any rate limit is
// charged, so a page that makes its visitors post here cannot use up their allowance either.
func jsonOnly(w http.ResponseWriter, r *http.Request) bool {
	// a cross-site page can post text/plain without a preflight; JSON from another origin needs one, and we answer none
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		writeErr(w, http.StatusUnsupportedMediaType, "json_only", nil)
		return false
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		writeErr(w, http.StatusForbidden, "cross_site", nil)
		return false
	}
	return true
}

// small serves the API calls with a body of a few hundred bytes: JSON only, and the whole request must arrive within
// smallBody. Set first, so an early answer (bad id, rate limit) does not leave the unread body under the 20 s timeout.
func (a *App) small(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(smallBody))
		if jsonOnly(w, r) {
			h(w, r)
		}
	}
}

func decode(w http.ResponseWriter, r *http.Request, max int64, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, max)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			w.Header().Set("Connection", "close")
			writeErr(w, http.StatusRequestEntityTooLarge, "too_large", nil)
		} else {
			writeErr(w, http.StatusBadRequest, "invalid_body", nil)
		}
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		writeErr(w, http.StatusBadRequest, "invalid_body", nil)
		return false
	}
	return true
}

type createReq struct {
	CT        string `json:"ct"`
	IV        b64    `json:"iv"`
	Read      b64    `json:"read"`
	Salt      b64    `json:"salt"`
	KDF       int    `json:"kdf"`
	Auth      b64    `json:"auth"`
	ExpiresIn int    `json:"expiresIn"`
	Views     int    `json:"views"`
	Receipt   bool   `json:"receipt"`
}

func (a *App) create(w http.ResponseWriter, r *http.Request) {
	if !jsonOnly(w, r) {
		return
	}
	if a.limited(w, r, rule{"create-m", 10, minute}, rule{"create-d", 100, day}) {
		return
	}
	keys := clientKeys(a.IP.Of(r))
	if !a.Uploads.Acquire(keys) {
		w.Header().Set("Retry-After", "5")
		writeErr(w, http.StatusTooManyRequests, "rate_limited", nil)
		return
	}
	defer a.Uploads.Release(keys)
	// a slot is held while the body arrives, so a trickling sender is cut off instead of holding it for long
	r.Body = paced(w, r.Body)
	var req createReq
	if !decode(w, r, maxCreate, &req) {
		return
	}
	if len(req.CT) > maxCTChars {
		writeErr(w, http.StatusRequestEntityTooLarge, "too_large", nil)
		return
	}
	ct, err := base64.RawURLEncoding.Strict().DecodeString(req.CT)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_ct", nil)
		return
	}
	// counts stored bytes per client by day and by note lifetime, so a few addresses cannot fill the storage cap
	bytesRules := []rule{{"create-bytes", dailyBytes, day}, {"create-bytes-m", monthBytes, month}}
	charged, ok := a.limitedAll(w, r, len(ct), bytesRules...)
	if !ok {
		return
	}
	// a client that hangs up mid-write must not cancel it: the row may land while the budget is refunded
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), opTimeout)
	defer cancel()
	c, err := a.Store.Create(ctx, store.CreateInput{
		CT: ct, IV: req.IV, Read: req.Read, Salt: req.Salt, Auth: req.Auth, KDF: req.KDF,
		Views: req.Views, ExpiresIn: req.ExpiresIn, Receipt: req.Receipt,
	})
	if err != nil {
		a.refund(r, len(ct), charged, bytesRules...)
	}
	var inv store.Invalid
	switch {
	case errors.As(err, &inv):
		writeErr(w, http.StatusBadRequest, inv.Error(), nil)
	case errors.Is(err, store.ErrFull):
		writeErr(w, http.StatusInsufficientStorage, "storage_full", nil)
	case err != nil:
		a.internal(w, err)
	default:
		writeJSON(w, http.StatusCreated, c)
	}
}

type readReq struct {
	Read b64 `json:"read"`
	Auth b64 `json:"auth"`
}

// noteID answers 404 itself for anything that is not a well-formed id.
func noteID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !idRE.MatchString(id) {
		notFound(w)
		return "", false
	}
	return id, true
}

func (a *App) meta(w http.ResponseWriter, r *http.Request) {
	if a.limited(w, r, rule{"open", 30, minute}) {
		return
	}
	id, ok := noteID(w, r)
	var req readReq
	if !ok || !decode(w, r, maxSmall, &req) {
		return
	}
	m, err := a.Store.Meta(r.Context(), id, req.Read)
	switch {
	case errors.Is(err, store.ErrNotFound):
		notFound(w)
	case err != nil:
		a.internal(w, err)
	default:
		writeJSON(w, http.StatusOK, struct {
			HasPassword bool      `json:"hasPassword"`
			Salt        b64       `json:"salt,omitempty"`
			KDF         int       `json:"kdf,omitempty"`
			ExpiresAt   time.Time `json:"expiresAt"`
			ViewsLeft   int       `json:"viewsLeft"`
		}{m.HasPassword, m.Salt, m.KDF, m.ExpiresAt, m.ViewsLeft})
	}
}

func (a *App) open(w http.ResponseWriter, r *http.Request) {
	if a.limited(w, r, rule{"open", 30, minute}) {
		return
	}
	id, ok := noteID(w, r)
	var req readReq
	if !ok || !decode(w, r, maxSmall, &req) {
		return
	}
	o, err := a.Store.Open(r.Context(), id, req.Read, req.Auth)
	var wp store.WrongPassphrase
	switch {
	case errors.Is(err, store.ErrNotFound):
		notFound(w)
	case errors.As(err, &wp):
		writeErr(w, http.StatusForbidden, "wrong_passphrase", &wp.AttemptsLeft)
	case errors.Is(err, store.ErrLocked):
		writeErr(w, http.StatusGone, "locked", nil)
	case errors.Is(err, store.ErrAuthRequired):
		writeErr(w, http.StatusBadRequest, "auth_required", nil)
	case err != nil:
		a.internal(w, err)
	default:
		writeJSON(w, http.StatusOK, struct {
			CT        b64 `json:"ct"`
			IV        b64 `json:"iv"`
			ViewsLeft int `json:"viewsLeft"`
		}{o.CT, o.IV, o.ViewsLeft})
	}
}

type tokenReq struct {
	Token string `json:"token"`
}

func (a *App) managed(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	if a.limited(w, r, rule{"manage", 30, minute}) {
		return "", "", false
	}
	id, ok := noteID(w, r)
	var req tokenReq
	if !ok || !decode(w, r, maxSmall, &req) {
		return "", "", false
	}
	if !manageRE.MatchString(req.Token) {
		// still one lookup, so a malformed token is not faster than a wrong one
		_, _ = a.Store.Status(r.Context(), id, "")
		notFound(w)
		return "", "", false
	}
	return id, req.Token, true
}

func (a *App) status(w http.ResponseWriter, r *http.Request) {
	id, token, ok := a.managed(w, r)
	if !ok {
		return
	}
	st, err := a.Store.Status(r.Context(), id, token)
	switch {
	case errors.Is(err, store.ErrNotFound):
		notFound(w)
	case err != nil:
		a.internal(w, err)
	default:
		writeJSON(w, http.StatusOK, st)
	}
}

func (a *App) destroy(w http.ResponseWriter, r *http.Request) {
	id, token, ok := a.managed(w, r)
	if !ok {
		return
	}
	err := a.Store.Destroy(r.Context(), id, token)
	switch {
	case errors.Is(err, store.ErrNotFound):
		notFound(w)
	case err != nil:
		a.internal(w, err)
	default:
		writeJSON(w, http.StatusOK, struct {
			OK bool `json:"ok"`
		}{true})
	}
}

func (a *App) health(w http.ResponseWriter, r *http.Request) {
	if a.limited(w, r, rule{"health", 30, minute}) {
		return
	}
	writeJSON(w, http.StatusOK, struct {
		OK      bool   `json:"ok"`
		Version string `json:"version"`
	}{true, a.Version})
}

// internal answers 500 and logs only the error text, which never carries request data.
func (a *App) internal(w http.ResponseWriter, err error) {
	a.Log.Printf("internal error: %v", err)
	writeErr(w, http.StatusInternalServerError, "internal", nil)
}
