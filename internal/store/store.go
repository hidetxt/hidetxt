// Package store keeps notes in one SQLite file and wipes their content as soon as it is gone.
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const (
	MaxFailed = 5
	KDFMin    = 600_000
	KDFMax    = 10_000_000
)

// CountsKeptDays is how long the daily totals stay; the sweep deletes older days.
const CountsKeptDays = 400

// Limits a sender can pick, presets or Custom.
const (
	ViewsMin  = 1
	ViewsMax  = 100
	ExpiryMin = 300
	ExpiryMax = 2592000
)

var (
	ErrNotFound     = errors.New("not_found")
	ErrLocked       = errors.New("locked")
	ErrAuthRequired = errors.New("auth_required")
	ErrFull         = errors.New("storage_full")
)

// WrongPassphrase is returned after a counted failed try.
type WrongPassphrase struct{ AttemptsLeft int }

func (WrongPassphrase) Error() string { return "wrong_passphrase" }

// Invalid names the field a create request got wrong.
type Invalid struct{ Field string }

func (e Invalid) Error() string { return "invalid_" + e.Field }

type Store struct {
	db  *sql.DB
	cap int64
	Now func() time.Time

	mu   sync.Mutex
	live int64 // bytes of ciphertext still readable, kept in step with every write
	// dirty: content was wiped but the log still holds it, so the next sweep checkpoints again
	dirty bool
}

// Open creates the data dir and database if needed. capBytes limits live ciphertext in total.
func Open(dir string, capBytes int64) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "hidetxt.db")
	q := url.Values{}
	for _, p := range []string{"journal_mode(WAL)", "synchronous(FULL)", "secure_delete(ON)", "foreign_keys(ON)", "busy_timeout(5000)"} {
		q.Add("_pragma", p)
	}
	q.Set("_txlock", "immediate")
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	// one connection: every write is serialized, so only one reader can take the last view
	db.SetMaxOpenConns(1)
	db.SetConnMaxLifetime(0)
	s := &Store{db: db, cap: capBytes, Now: time.Now}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	for _, f := range []string{path, path + "-wal", path + "-shm"} {
		if _, err := os.Stat(f); err == nil {
			_ = os.Chmod(f, 0o600)
		}
	}
	// a crash between a wipe and its checkpoint leaves the old content in the log until now
	s.checkpoint()
	if err := s.resum(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

// OpenExisting opens the server's database read-only, without creating or migrating anything.
func OpenExisting(dir string) (*Store, error) {
	path := filepath.Join(dir, "hidetxt.db")
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	q := url.Values{}
	for _, p := range []string{"busy_timeout(5000)", "query_only(1)"} {
		q.Add("_pragma", p)
	}
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return &Store{db: db, Now: time.Now}, nil
}

var migrations = []string{
	`CREATE TABLE notes (
		id TEXT PRIMARY KEY,
		ct BLOB,
		iv BLOB NOT NULL,
		salt BLOB,
		kdf INTEGER,
		auth_hash BLOB,
		read_hash BLOB NOT NULL,
		manage_hash BLOB NOT NULL,
		failed INTEGER NOT NULL DEFAULT 0,
		views INTEGER NOT NULL,
		views_left INTEGER NOT NULL,
		created_at INTEGER NOT NULL,
		expires_at INTEGER NOT NULL,
		receipt INTEGER NOT NULL,
		gone_at INTEGER,
		gone_reason TEXT
	);
	CREATE INDEX notes_expires ON notes(expires_at);
	CREATE TABLE reads (
		note_id TEXT NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
		at INTEGER NOT NULL
	);
	CREATE INDEX reads_note ON reads(note_id);`,
	// totals per UTC day and event with no id; outcomes are counted when the expired record is deleted
	`CREATE TABLE counts (
		day TEXT NOT NULL,
		event TEXT NOT NULL,
		n INTEGER NOT NULL,
		PRIMARY KEY (day, event)
	) WITHOUT ROWID;`,
}

func (s *Store) migrate() error {
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	for i := v; i < len(migrations); i++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) resum(ctx context.Context) error {
	var n int64
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(length(ct)), 0) FROM notes WHERE ct IS NOT NULL`).Scan(&n); err != nil {
		return err
	}
	s.mu.Lock()
	s.live = n
	s.mu.Unlock()
	return nil
}

func (s *Store) addLive(d int64) {
	s.mu.Lock()
	s.live += d
	s.mu.Unlock()
}

// Live is the ciphertext currently counted against the cap.
func (s *Store) Live() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.live
}

func ms(t time.Time) int64 { return t.UnixMilli() }

func hash(b []byte) []byte { h := sha256.Sum256(b); return h[:] }

func randB64(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// dummy is compared against when no row exists, so a missing note costs the same work as a wrong token.
var dummy = hash([]byte("hidetxt"))

func same(stored, given []byte) bool {
	if stored == nil {
		subtle.ConstantTimeCompare(dummy, given)
		return false
	}
	return subtle.ConstantTimeCompare(stored, given) == 1
}

type CreateInput struct {
	CT, IV, Read     []byte
	Salt, Auth       []byte // both set for a passphrase note, both nil otherwise
	KDF              int
	Views, ExpiresIn int
	Receipt          bool
}

type Created struct {
	ID        string    `json:"id"`
	Manage    string    `json:"manage"`
	ExpiresAt time.Time `json:"expiresAt"`
	Views     int       `json:"views"`
}

func (in *CreateInput) validate() error {
	switch {
	case len(in.CT) < 17:
		return Invalid{"ct"}
	case len(in.IV) != 12:
		return Invalid{"iv"}
	case len(in.Read) != 32:
		return Invalid{"read"}
	case in.Views < ViewsMin || in.Views > ViewsMax:
		return Invalid{"views"}
	case in.ExpiresIn < ExpiryMin || in.ExpiresIn > ExpiryMax:
		return Invalid{"expiry"}
	}
	if in.Salt != nil || in.Auth != nil || in.KDF != 0 {
		switch {
		case len(in.Salt) != 16:
			return Invalid{"salt"}
		case len(in.Auth) != 32:
			return Invalid{"auth"}
		case in.KDF < KDFMin || in.KDF > KDFMax:
			return Invalid{"kdf"}
		}
	}
	return nil
}

func (s *Store) Create(ctx context.Context, in CreateInput) (*Created, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	now := s.Now()
	c := &Created{ID: randB64(16), Manage: randB64(24), ExpiresAt: now.Add(time.Duration(in.ExpiresIn) * time.Second).UTC().Truncate(time.Millisecond), Views: in.Views}
	var salt, authHash any
	var kdf any
	if in.Salt != nil {
		salt, authHash, kdf = in.Salt, hash(in.Auth), in.KDF
	}
	size := int64(len(in.CT))
	// the cap check and the count move together, so parallel creates cannot overshoot it
	s.mu.Lock()
	if s.live+size > s.cap {
		s.mu.Unlock()
		return nil, ErrFull
	}
	s.live += size
	s.mu.Unlock()
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO notes (id, ct, iv, salt, kdf, auth_hash, read_hash, manage_hash,
			views, views_left, created_at, expires_at, receipt) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			c.ID, in.CT, in.IV, salt, kdf, authHash, hash(in.Read), hash([]byte(c.Manage)),
			in.Views, in.Views, ms(now), ms(c.ExpiresAt), in.Receipt); err != nil {
			return err
		}
		return count(ctx, tx, "created", now, 1)
	})
	if err != nil {
		// the driver can report a cancelled context for a row it already committed: ask the table, not the error
		if ctx.Err() != nil && s.stored(c.ID) {
			return c, nil
		}
		s.addLive(-size)
		return nil, err
	}
	return c, nil
}

func (s *Store) stored(id string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var one int
	return s.db.QueryRowContext(ctx, `SELECT 1 FROM notes WHERE id = ?`, id).Scan(&one) == nil
}

type Meta struct {
	HasPassword bool      `json:"hasPassword"`
	Salt        []byte    `json:"salt,omitempty"`
	KDF         int       `json:"kdf,omitempty"`
	ExpiresAt   time.Time `json:"expiresAt"`
	ViewsLeft   int       `json:"viewsLeft"`
}

// Meta needs the read token: an ID from a log or a guess learns nothing, not even that the note exists.
func (s *Store) Meta(ctx context.Context, id string, read []byte) (*Meta, error) {
	var readHash, salt []byte
	var hasCT bool
	var kdf sql.NullInt64
	var exp int64
	var left int
	err := s.db.QueryRowContext(ctx, `SELECT read_hash, ct IS NOT NULL, salt, kdf, expires_at, views_left FROM notes WHERE id = ?`, id).
		Scan(&readHash, &hasCT, &salt, &kdf, &exp, &left)
	if errors.Is(err, sql.ErrNoRows) {
		readHash = nil
	} else if err != nil {
		return nil, err
	}
	if !same(readHash, hash(read)) || !hasCT || exp <= ms(s.Now()) {
		return nil, ErrNotFound
	}
	return &Meta{HasPassword: salt != nil, Salt: salt, KDF: int(kdf.Int64), ExpiresAt: time.UnixMilli(exp).UTC(), ViewsLeft: left}, nil
}

type Opened struct {
	CT        []byte `json:"ct"`
	IV        []byte `json:"iv"`
	ViewsLeft int    `json:"viewsLeft"`
}

// Open takes a view. auth is nil when the reader sent no passphrase verifier.
func (s *Store) Open(ctx context.Context, id string, read, auth []byte) (*Opened, error) {
	now := s.Now()
	var res *Opened
	var failure error
	var wiped int64 // size of the content this call deleted, counted once the transaction is committed
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var ct, iv, authHash, readHash []byte
		var failed, left int
		var exp int64
		var receipt, hasCT bool
		// the ciphertext is read only after the token matched, so a miss takes the same time for any note size
		err := tx.QueryRowContext(ctx, `SELECT ct IS NOT NULL, auth_hash, read_hash, failed, views_left, expires_at, receipt FROM notes WHERE id = ?`, id).
			Scan(&hasCT, &authHash, &readHash, &failed, &left, &exp, &receipt)
		if errors.Is(err, sql.ErrNoRows) {
			readHash = nil
		} else if err != nil {
			return err
		}
		if !same(readHash, hash(read)) || !hasCT || exp <= ms(now) {
			failure = ErrNotFound
			return nil
		}
		if err := tx.QueryRowContext(ctx, `SELECT ct, iv FROM notes WHERE id = ?`, id).Scan(&ct, &iv); err != nil {
			return err
		}
		if authHash != nil {
			// a missing verifier is a client bug or a probe, not a guess, so it costs no try
			if auth == nil {
				failure = ErrAuthRequired
				return nil
			}
			if !same(authHash, hash(auth)) {
				failed++
				if failed >= MaxFailed {
					wiped = int64(len(ct))
					failure = ErrLocked
					return s.gone(ctx, tx, id, receipt, "locked", now)
				}
				failure = WrongPassphrase{MaxFailed - failed}
				_, err := tx.ExecContext(ctx, `UPDATE notes SET failed = ? WHERE id = ?`, failed, id)
				return err
			}
		}
		left--
		// a correct passphrase resets the counter, so typos spread over several readers don't destroy it
		if _, err := tx.ExecContext(ctx, `UPDATE notes SET views_left = ?, failed = 0 WHERE id = ?`, left, id); err != nil {
			return err
		}
		if receipt {
			if _, err := tx.ExecContext(ctx, `INSERT INTO reads (note_id, at) VALUES (?, ?)`, id, ms(now)); err != nil {
				return err
			}
		}
		res = &Opened{CT: ct, IV: iv, ViewsLeft: left}
		if left == 0 {
			wiped = int64(len(ct))
			return s.gone(ctx, tx, id, receipt, "read", now)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if wiped > 0 {
		s.wiped(wiped)
	}
	return res, failure
}

// gone wipes the content; a content-free row stays until expiry so the status link can say what happened.
func (s *Store) gone(ctx context.Context, tx *sql.Tx, id string, receipt bool, reason string, now time.Time) error {
	var at any
	if receipt {
		at = ms(now)
	}
	_, err := tx.ExecContext(ctx, `UPDATE notes SET ct = NULL, salt = NULL, auth_hash = NULL, kdf = NULL,
		gone_at = ?, gone_reason = ? WHERE id = ?`, at, reason, id)
	return err
}

// wiped runs after a committed deletion: the size leaves the cap, the log is cut.
func (s *Store) wiped(size int64) {
	s.addLive(-size)
	s.mu.Lock()
	s.dirty = true
	s.mu.Unlock()
	s.checkpoint()
}

// checkpoint writes the zeroed pages back and cuts the log, so no copy of the content stays in it. It does not use
// the request's context: a reader that hangs up right after the commit must not leave the content in the log.
// If a reader blocks it, dirty stays set and the next sweep tries again.
func (s *Store) checkpoint() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var busy, logPages, done int
	err := s.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logPages, &done)
	if err == nil && busy == 0 {
		s.mu.Lock()
		s.dirty = false
		s.mu.Unlock()
	}
}

func (s *Store) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

type Status struct {
	State     string      `json:"state"`
	Created   time.Time   `json:"created"`
	ExpiresAt time.Time   `json:"expiresAt"`
	Views     int         `json:"views"`
	ViewsLeft int         `json:"viewsLeft"`
	Reads     []time.Time `json:"reads"`
	GoneAt    *time.Time  `json:"goneAt"`
}

type row struct {
	manageHash []byte
	hasCT      bool
	views      int
	left       int
	created    int64
	exp        int64
	receipt    bool
	goneAt     sql.NullInt64
	reason     sql.NullString
	size       int64
}

func scanManaged(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id, token string) (*row, error) {
	var r row
	err := q.QueryRowContext(ctx, `SELECT manage_hash, ct IS NOT NULL, COALESCE(length(ct), 0), views, views_left, created_at, expires_at, receipt, gone_at, gone_reason FROM notes WHERE id = ?`, id).
		Scan(&r.manageHash, &r.hasCT, &r.size, &r.views, &r.left, &r.created, &r.exp, &r.receipt, &r.goneAt, &r.reason)
	if errors.Is(err, sql.ErrNoRows) {
		r.manageHash = nil
	} else if err != nil {
		return nil, err
	}
	if !same(r.manageHash, hash([]byte(token))) {
		return nil, ErrNotFound
	}
	return &r, nil
}

func (s *Store) Status(ctx context.Context, id, token string) (*Status, error) {
	now := s.Now()
	r, err := scanManaged(ctx, s.db, id, token)
	if err != nil {
		return nil, err
	}
	opened := r.left < r.views
	st := &Status{Created: time.UnixMilli(r.created).UTC(), ExpiresAt: time.UnixMilli(r.exp).UTC(), Views: r.views, ViewsLeft: r.left}
	switch {
	case r.reason.Valid:
		st.State = r.reason.String
	case r.exp <= ms(now) && opened:
		st.State = "expired_read"
	case r.exp <= ms(now):
		st.State = "expired"
	case opened:
		st.State = "partially_read"
	default:
		st.State = "unread"
	}
	if r.goneAt.Valid {
		t := time.UnixMilli(r.goneAt.Int64).UTC()
		st.GoneAt = &t
	}
	if r.receipt {
		st.Reads = []time.Time{}
		rows, err := s.db.QueryContext(ctx, `SELECT at FROM reads WHERE note_id = ? ORDER BY at`, id)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var at int64
			if err := rows.Scan(&at); err != nil {
				return nil, err
			}
			st.Reads = append(st.Reads, time.UnixMilli(at).UTC())
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return st, nil
}

// Destroy wipes a live note. Inside the write lock, so it cannot relabel a note its last reader just took.
func (s *Store) Destroy(ctx context.Context, id, token string) error {
	now := s.Now()
	var wiped int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		r, err := scanManaged(ctx, tx, id, token)
		if err != nil {
			return err
		}
		if r.hasCT && r.exp > ms(now) {
			wiped = r.size
			return s.gone(ctx, tx, id, r.receipt, "destroyed", now)
		}
		return nil
	})
	if err == nil && wiped > 0 {
		s.wiped(wiped)
	}
	return err
}

// Sweep removes every note past its expiry.
func (s *Store) Sweep(ctx context.Context) (int64, error) {
	now := s.Now()
	cut := ms(now)
	var n, freed int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(length(ct)), 0) FROM notes WHERE expires_at <= ?`, cut).Scan(&freed); err != nil {
			return err
		}
		// outcomes are counted when the expired record is deleted, never at the moment a note is read
		var read, destroyed, locked, expired, views int64
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FILTER (WHERE gone_reason = 'read'), COUNT(*) FILTER (WHERE gone_reason = 'destroyed'),
			COUNT(*) FILTER (WHERE gone_reason = 'locked'), COUNT(*) FILTER (WHERE gone_reason IS NULL), COALESCE(SUM(views - views_left), 0)
			FROM notes WHERE expires_at <= ?`, cut).Scan(&read, &destroyed, &locked, &expired, &views); err != nil {
			return err
		}
		for _, c := range []struct {
			event string
			n     int64
		}{{"read", read}, {"destroyed", destroyed}, {"locked", locked}, {"expired", expired}, {"views", views}} {
			if c.n > 0 {
				if err := count(ctx, tx, c.event, now, c.n); err != nil {
					return err
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM counts WHERE day < ?`, now.UTC().AddDate(0, 0, -CountsKeptDays).Format(time.DateOnly)); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM notes WHERE expires_at <= ?`, cut)
		if err != nil {
			return err
		}
		n, _ = res.RowsAffected()
		return nil
	})
	if err != nil {
		return 0, err
	}
	if n > 0 {
		s.wiped(freed)
	} else if s.isDirty() {
		s.checkpoint()
	}
	return n, nil
}

func (s *Store) isDirty() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dirty
}

func count(ctx context.Context, tx *sql.Tx, event string, now time.Time, n int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO counts (day, event, n) VALUES (?, ?, ?)
		ON CONFLICT (day, event) DO UPDATE SET n = n + excluded.n`, now.UTC().Format(time.DateOnly), event, n)
	return err
}

// DayCount is one UTC day: Created on the day of creation, outcomes and views on the day the expired record is deleted.
type DayCount struct {
	Day                                              string
	Created, Read, Destroyed, Locked, Expired, Views int64
}

// Counts returns the last days of totals, oldest first, skipping days with no events.
func (s *Store) Counts(ctx context.Context, days int) ([]DayCount, error) {
	from := s.Now().UTC().AddDate(0, 0, 1-days).Format(time.DateOnly)
	rows, err := s.db.QueryContext(ctx, `SELECT day, event, n FROM counts WHERE day >= ? ORDER BY day`, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DayCount
	for rows.Next() {
		var day, event string
		var n int64
		if err := rows.Scan(&day, &event, &n); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].Day != day {
			out = append(out, DayCount{Day: day})
		}
		d := &out[len(out)-1]
		switch event {
		case "created":
			d.Created = n
		case "read":
			d.Read = n
		case "destroyed":
			d.Destroyed = n
		case "locked":
			d.Locked = n
		case "expired":
			d.Expired = n
		case "views":
			d.Views = n
		}
	}
	return out, rows.Err()
}
