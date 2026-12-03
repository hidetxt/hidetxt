package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

var ctx = context.Background()

func newStore(t *testing.T, capBytes int64) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(dir, capBytes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, dir
}

func rnd(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func input(views int) CreateInput {
	return CreateInput{CT: rnd(2000), IV: rnd(12), Read: rnd(32), Views: views, ExpiresIn: 3600}
}

func withPass(in CreateInput) CreateInput {
	in.Salt, in.Auth, in.KDF = rnd(16), rnd(32), KDFMin
	return in
}

func TestOpenTakesViewsThenGone(t *testing.T) {
	s, _ := newStore(t, 1<<30)
	in := input(2)
	c, err := s.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	for want := 1; want >= 0; want-- {
		o, err := s.Open(ctx, c.ID, in.Read, nil)
		if err != nil || o.ViewsLeft != want || !bytes.Equal(o.CT, in.CT) {
			t.Fatalf("view: %v %+v", err, o)
		}
	}
	if _, err := s.Open(ctx, c.ID, in.Read, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("third open: %v", err)
	}
	st, err := s.Status(ctx, c.ID, c.Manage)
	if err != nil || st.State != "read" || st.Reads != nil {
		t.Fatalf("status %v %+v", err, st)
	}
	if s.Live() != 0 {
		t.Fatalf("live %d", s.Live())
	}
}

func TestSameAnswerWithoutTheRightToken(t *testing.T) {
	s, _ := newStore(t, 1<<30)
	in := input(1)
	c, _ := s.Create(ctx, in)
	for name, err := range map[string]error{
		"meta unknown id": second(s.Meta(ctx, "AAAAAAAAAAAAAAAAAAAAAA", in.Read)),
		"meta wrong read": second(s.Meta(ctx, c.ID, rnd(32))),
		"open unknown id": second(s.Open(ctx, "AAAAAAAAAAAAAAAAAAAAAA", in.Read, nil)),
		"open wrong read": second(s.Open(ctx, c.ID, rnd(32), nil)),
		"status wrong":    second(s.Status(ctx, c.ID, "x")),
		"status unknown":  second(s.Status(ctx, "AAAAAAAAAAAAAAAAAAAAAA", c.Manage)),
		"destroy wrong":   s.Destroy(ctx, c.ID, "x"),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// a wrong read token must not use up the view
	if o, err := s.Open(ctx, c.ID, in.Read, nil); err != nil || o.ViewsLeft != 0 {
		t.Fatalf("real open: %v", err)
	}
}

func second[T any](_ T, err error) error { return err }

func TestLastViewGoesToOneReader(t *testing.T) {
	s, _ := newStore(t, 1<<30)
	for run := 0; run < 50; run++ {
		in := input(1)
		c, _ := s.Create(ctx, in)
		var wg sync.WaitGroup
		var mu sync.Mutex
		wins := 0
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := s.Open(ctx, c.ID, in.Read, nil); err == nil {
					mu.Lock()
					wins++
					mu.Unlock()
				} else if !errors.Is(err, ErrNotFound) {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		if wins != 1 {
			t.Fatalf("run %d: %d readers got the note", run, wins)
		}
	}
}

func TestPassphrase(t *testing.T) {
	s, _ := newStore(t, 1<<30)
	in := withPass(input(3))
	c, _ := s.Create(ctx, in)
	if _, err := s.Open(ctx, c.ID, in.Read, nil); !errors.Is(err, ErrAuthRequired) {
		t.Fatalf("no auth: %v", err)
	}
	m, err := s.Meta(ctx, c.ID, in.Read)
	if err != nil || !m.HasPassword || !bytes.Equal(m.Salt, in.Salt) || m.KDF != KDFMin {
		t.Fatalf("meta %v %+v", err, m)
	}
	for i := 1; i <= 4; i++ {
		var wp WrongPassphrase
		if _, err := s.Open(ctx, c.ID, in.Read, rnd(32)); !errors.As(err, &wp) || wp.AttemptsLeft != MaxFailed-i {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	// a right passphrase resets the count
	if _, err := s.Open(ctx, c.ID, in.Read, in.Auth); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		s.Open(ctx, c.ID, in.Read, rnd(32))
	}
	if _, err := s.Open(ctx, c.ID, in.Read, rnd(32)); !errors.Is(err, ErrLocked) {
		t.Fatalf("5th: %v", err)
	}
	if _, err := s.Open(ctx, c.ID, in.Read, in.Auth); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after lock: %v", err)
	}
	if st, _ := s.Status(ctx, c.ID, c.Manage); st.State != "locked" {
		t.Fatalf("state %s", st.State)
	}
}

func TestExpiryAndSweep(t *testing.T) {
	s, _ := newStore(t, 1<<30)
	now := time.Now()
	s.Now = func() time.Time { return now }
	in := input(1)
	in.ExpiresIn = 300
	c, _ := s.Create(ctx, in)
	s.Now = func() time.Time { return now.Add(300*time.Second - time.Millisecond) }
	if _, err := s.Meta(ctx, c.ID, in.Read); err != nil {
		t.Fatalf("before expiry: %v", err)
	}
	s.Now = func() time.Time { return now.Add(300 * time.Second) }
	if _, err := s.Open(ctx, c.ID, in.Read, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("at expiry: %v", err)
	}
	if st, _ := s.Status(ctx, c.ID, c.Manage); st.State != "expired" {
		t.Fatalf("state %s", st.State)
	}
	if n, err := s.Sweep(ctx); err != nil || n != 1 || s.Live() != 0 {
		t.Fatalf("sweep %d %v live %d", n, err, s.Live())
	}
	if _, err := s.Status(ctx, c.ID, c.Manage); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after sweep: %v", err)
	}
}

func TestReceiptAndDestroy(t *testing.T) {
	s, _ := newStore(t, 1<<30)
	in := input(3)
	in.Receipt = true
	c, _ := s.Create(ctx, in)
	s.Open(ctx, c.ID, in.Read, nil)
	if err := s.Destroy(ctx, c.ID, c.Manage); err != nil {
		t.Fatal(err)
	}
	st, _ := s.Status(ctx, c.ID, c.Manage)
	if st.State != "destroyed" || len(st.Reads) != 1 || st.GoneAt == nil {
		t.Fatalf("%+v", st)
	}
	// destroying a gone note changes nothing
	if err := s.Destroy(ctx, c.ID, c.Manage); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.Status(ctx, c.ID, c.Manage); st.State != "destroyed" {
		t.Fatal(st.State)
	}
}

func TestDestroyRacingLastReadKeepsOneLabel(t *testing.T) {
	s, _ := newStore(t, 1<<30)
	for run := 0; run < 30; run++ {
		in := input(1)
		c, _ := s.Create(ctx, in)
		var wg sync.WaitGroup
		var openErr error
		wg.Add(2)
		go func() { defer wg.Done(); _, openErr = s.Open(ctx, c.ID, in.Read, nil) }()
		go func() { defer wg.Done(); s.Destroy(ctx, c.ID, c.Manage) }()
		wg.Wait()
		st, _ := s.Status(ctx, c.ID, c.Manage)
		if (openErr == nil) != (st.State == "read") {
			t.Fatalf("run %d: open %v but state %s", run, openErr, st.State)
		}
	}
}

func TestCreateValidation(t *testing.T) {
	s, _ := newStore(t, 1<<30)
	bad := []func(*CreateInput){
		func(in *CreateInput) { in.Views = 0 },
		func(in *CreateInput) { in.Views = 101 },
		func(in *CreateInput) { in.ExpiresIn = 299 },
		func(in *CreateInput) { in.ExpiresIn = 2592001 },
		func(in *CreateInput) { in.IV = rnd(11) },
		func(in *CreateInput) { in.Read = rnd(31) },
		func(in *CreateInput) { in.CT = rnd(16) },
		func(in *CreateInput) { *in = withPass(*in); in.KDF = KDFMin - 1 },
		func(in *CreateInput) { *in = withPass(*in); in.Auth = nil },
		func(in *CreateInput) { in.Salt = rnd(16) },
	}
	for i, f := range bad {
		in := input(1)
		f(&in)
		var inv Invalid
		if _, err := s.Create(ctx, in); !errors.As(err, &inv) {
			t.Errorf("case %d: %v", i, err)
		}
	}
}

func TestCustomLimits(t *testing.T) {
	s, _ := newStore(t, 1<<30)
	for _, c := range [][2]int{{1, 300}, {4, 7200}, {100, 2592000}, {37, 5400}} {
		in := input(c[0])
		in.ExpiresIn = c[1]
		if _, err := s.Create(ctx, in); err != nil {
			t.Errorf("views %d expiry %d: %v", c[0], c[1], err)
		}
	}
}

func TestStorageCap(t *testing.T) {
	s, _ := newStore(t, 5000)
	a, b := input(1), input(1)
	ca, err := s.Create(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, input(1)); !errors.Is(err, ErrFull) {
		t.Fatalf("over cap: %v", err)
	}
	s.Open(ctx, ca.ID, a.Read, nil)
	if _, err := s.Create(ctx, input(1)); err != nil {
		t.Fatalf("room freed by a read: %v", err)
	}
}

func TestCountSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir, 1<<30)
	s.Create(ctx, input(1))
	s.Close()
	s2, err := Open(dir, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if s2.Live() != 2000 {
		t.Fatalf("live %d", s2.Live())
	}
}

// The promise on the site: once a note is gone, its ciphertext is in none of the database files.
func TestGoneContentLeavesNoBytes(t *testing.T) {
	cases := map[string]func(s *Store, c *Created, in CreateInput){
		"last read": func(s *Store, c *Created, in CreateInput) {
			if _, err := s.Open(ctx, c.ID, in.Read, in.Auth); err != nil {
				panic(err)
			}
		},
		"destroy": func(s *Store, c *Created, in CreateInput) { s.Destroy(ctx, c.ID, c.Manage) },
		"lock": func(s *Store, c *Created, in CreateInput) {
			for i := 0; i < MaxFailed; i++ {
				s.Open(ctx, c.ID, in.Read, rnd(32))
			}
		},
		"expiry": func(s *Store, c *Created, in CreateInput) {
			s.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
			s.Sweep(ctx)
		},
	}
	for name, gone := range cases {
		t.Run(name, func(t *testing.T) {
			s, dir := newStore(t, 1<<30)
			// keep other live notes around so the file is not simply emptied
			for i := 0; i < 3; i++ {
				s.Create(ctx, input(1))
			}
			in := withPass(input(1))
			in.CT = rnd(300_000) // spills into overflow pages
			c, err := s.Create(ctx, in)
			if err != nil {
				t.Fatal(err)
			}
			if !inFiles(t, dir, in.CT[1000:1064]) {
				t.Fatal("probe not found before deletion, test is blind")
			}
			gone(s, c, in)
			for _, probe := range [][]byte{in.CT[:64], in.CT[150_000:150_064], in.CT[len(in.CT)-64:], in.Salt, hash(in.Auth)} {
				if inFiles(t, dir, probe) {
					t.Fatalf("content still on disk after %s", name)
				}
			}
		})
	}
}

func inFiles(t *testing.T, dir string, probe []byte) bool {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "hidetxt.db*"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, probe) {
			return true
		}
	}
	return false
}

// A checkpoint that cannot finish (here a reader holds an old snapshot) leaves the content in the log; the next
// sweep must finish the job even when nothing expired.
func TestBlockedCheckpointIsRetriedBySweep(t *testing.T) {
	s, dir := newStore(t, 1<<30)
	s.Create(ctx, input(1))
	in := input(1)
	in.CT = rnd(50_000)
	c, err := s.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	other, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "hidetxt.db")+"?_pragma=busy_timeout(100)")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	reader, err := other.Begin()
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := reader.QueryRow(`SELECT count(*) FROM notes`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(ctx, c.ID, in.Read, nil); err != nil {
		t.Fatal(err)
	}
	if !s.isDirty() {
		t.Fatal("checkpoint reported done while a reader held the log, test is blind")
	}
	reader.Rollback()
	if _, err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if s.isDirty() || inFiles(t, dir, in.CT[1000:1064]) {
		t.Fatal("content still in the log after the sweep")
	}
}

func TestCountsByDayWithoutIDs(t *testing.T) {
	s, dir := newStore(t, 1<<30)
	day1 := time.Date(2026, 11, 30, 23, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return day1 }

	read := input(1)
	c1, _ := s.Create(ctx, read)
	if _, err := s.Open(ctx, c1.ID, read.Read, nil); err != nil {
		t.Fatal(err)
	}
	c2, _ := s.Create(ctx, input(1))
	if err := s.Destroy(ctx, c2.ID, c2.Manage); err != nil {
		t.Fatal(err)
	}
	locked := withPass(input(1))
	c3, _ := s.Create(ctx, locked)
	for i := 0; i < MaxFailed; i++ {
		s.Open(ctx, c3.ID, locked.Read, rnd(32))
	}
	partly := input(3)
	c4, _ := s.Create(ctx, partly)
	if _, err := s.Open(ctx, c4.ID, partly.Read, nil); err != nil {
		t.Fatal(err)
	}
	exp := input(1)
	exp.ExpiresIn = 300
	if _, err := s.Create(ctx, exp); err != nil {
		t.Fatal(err)
	}
	s.Open(ctx, "nope", rnd(32), nil)

	// before any record expires only creations are counted: nothing records when a note was read
	got, err := s.Counts(ctx, 30)
	if err != nil || len(got) != 1 || got[0] != (DayCount{Day: "2026-11-30", Created: 5}) {
		t.Fatalf("before expiry: %+v %v", got, err)
	}
	if n, err := s.Sweep(ctx); err != nil || n != 0 {
		t.Fatalf("sweep before expiry: %d %v", n, err)
	}
	s.Now = func() time.Time { return day1.Add(3 * time.Hour) }
	if _, err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}

	got, err = s.Counts(ctx, 30)
	if err != nil {
		t.Fatal(err)
	}
	want := []DayCount{
		{Day: "2026-11-30", Created: 5},
		{Day: "2026-12-01", Read: 1, Destroyed: 1, Locked: 1, Expired: 2, Views: 2},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("counts:\n got %+v\nwant %+v", got, want)
	}

	db, err := sql.Open("sqlite", filepath.Join(dir, "hidetxt.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT name FROM pragma_table_info('counts')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var c string
		rows.Scan(&c)
		cols = append(cols, c)
	}
	if fmt.Sprint(cols) != "[day event n]" {
		t.Fatalf("counts columns: %v", cols)
	}
}

func TestCountsKeepNoReadDay(t *testing.T) {
	s, _ := newStore(t, 1<<30)
	created := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return created }
	in := input(1)
	in.ExpiresIn = 2592000
	c, _ := s.Create(ctx, in)
	s.Now = func() time.Time { return created.AddDate(0, 0, 4) }
	if _, err := s.Open(ctx, c.ID, in.Read, nil); err != nil {
		t.Fatal(err)
	}
	s.Now = func() time.Time { return created.AddDate(0, 0, 40) }
	if _, err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := s.Counts(ctx, 60)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range got {
		if d.Day == "2026-11-05" {
			t.Fatalf("the read day is in the counts: %+v", got)
		}
	}
	if len(got) != 2 || got[1].Read != 1 || got[1].Views != 1 {
		t.Fatalf("counts: %+v", got)
	}
}

func TestCountsWindow(t *testing.T) {
	s, _ := newStore(t, 1<<30)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now.AddDate(0, 0, -40) }
	s.Create(ctx, input(1))
	s.Now = func() time.Time { return now }
	s.Create(ctx, input(1))
	got, err := s.Counts(ctx, 7)
	if err != nil || len(got) != 1 || got[0].Day != "2026-11-30" || got[0].Created != 1 {
		t.Fatalf("window: %+v %v", got, err)
	}
}

func TestOpenExistingIsReadOnly(t *testing.T) {
	dir := t.TempDir()
	if _, err := OpenExisting(dir); err == nil {
		t.Fatal("opened a database that does not exist")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("created files: %v", entries)
	}
	s, sdir := newStore(t, 1<<30)
	s.Create(ctx, input(1))
	ro, err := OpenExisting(sdir)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if got, err := ro.Counts(ctx, 1); err != nil || len(got) != 1 {
		t.Fatalf("read next to the server: %+v %v", got, err)
	}
	if _, err := ro.Create(ctx, input(1)); err == nil {
		t.Fatal("wrote through a read-only store")
	}
}

func TestCountsExpireAfterKeptDays(t *testing.T) {
	s, _ := newStore(t, 1<<30)
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return start }
	s.Create(ctx, input(1))
	s.Now = func() time.Time { return start.AddDate(0, 0, CountsKeptDays) }
	s.Sweep(ctx)
	if got, _ := s.Counts(ctx, CountsKeptDays+10); len(got) != 2 || got[0].Day != "2026-01-01" {
		t.Fatalf("kept day deleted early: %+v", got)
	}
	s.Now = func() time.Time { return start.AddDate(0, 0, CountsKeptDays+1) }
	s.Sweep(ctx)
	if got, _ := s.Counts(ctx, CountsKeptDays+10); len(got) != 1 || got[0].Day == "2026-01-01" {
		t.Fatalf("old day kept: %+v", got)
	}
}
