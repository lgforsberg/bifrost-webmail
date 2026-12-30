package session

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := NewStore(t.TempDir()+"/sessions.db", [32]byte{7}, 7, 30)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// The connection settings must actually apply: a driver that does not know
// the DSN's spelling ignores it without a word.
func TestStoreSettingsApply(t *testing.T) {
	s := newTestStore(t)

	var mode string
	var busy, fk int
	if err := s.db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow("PRAGMA busy_timeout").Scan(&busy); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(mode, "wal") || busy != 5000 || fk != 1 {
		t.Errorf("journal_mode=%s busy_timeout=%d foreign_keys=%d, want wal 5000 1", mode, busy, fk)
	}
}

// Every request reads its session and now and then writes to it. Many at
// once must all succeed rather than fail with "database is locked".
func TestStoreConcurrentReadsAndWrites(t *testing.T) {
	s := newTestStore(t)
	sess, err := s.Create(AccountSession{Email: "lg@example.com", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 400)
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				got, err := s.GetMultiple([]string{sess.ID})
				if err != nil {
					errs <- fmt.Errorf("get: %w", err)
				} else if len(got) != 1 {
					errs <- fmt.Errorf("get: %d sessions, want 1", len(got))
				}
				if err := s.Touch(sess.ID); err != nil {
					errs <- fmt.Errorf("touch: %w", err)
				}
				if i%4 == 0 {
					other, err := s.Create(AccountSession{Email: "other@example.com"})
					if err != nil {
						errs <- fmt.Errorf("create: %w", err)
					} else if err := s.Delete(other.ID); err != nil {
						errs <- fmt.Errorf("delete: %w", err)
					}
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestGetMultipleLimitsAndDeduplicates(t *testing.T) {
	s := newTestStore(t)
	a, _ := s.Create(AccountSession{Email: "a@example.com"})
	b, _ := s.Create(AccountSession{Email: "b@example.com"})

	got, err := s.GetMultiple([]string{b.ID, a.ID, b.ID, "", "nonexistent", a.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != b.ID || got[1].ID != a.ID {
		t.Errorf("got %d sessions, want b then a once each", len(got))
	}

	// A cookie stuffed with IDs is cut off, not turned into a huge query.
	ids := make([]string, 5000)
	for i := range ids {
		ids[i] = fmt.Sprintf("bogus-%d", i)
	}
	ids = append(ids, a.ID)
	got, err = s.GetMultiple(ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("an ID past the limit was looked up")
	}
}

// Deleting a session takes its preferences with it.
func TestDeleteCascadesToPreferences(t *testing.T) {
	s := newTestStore(t)
	sess, _ := s.Create(AccountSession{Email: "a@example.com"})
	if err := s.SetPreference(sess.ID, "a@example.com", "theme", "dark"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(sess.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM preferences").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("%d preferences left behind", n)
	}
}

// Passwords are not readable in the database file.
func TestAccountIsEncryptedAtRest(t *testing.T) {
	s := newTestStore(t)
	sess, _ := s.Create(AccountSession{Email: "a@example.com", Password: "correct horse battery"})

	var blob []byte
	if err := s.db.QueryRow("SELECT account_encrypted FROM sessions WHERE id = ?", s.ref(sess.ID)).Scan(&blob); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(blob), "correct horse") || strings.Contains(string(blob), "a@example.com") {
		t.Error("the account is stored in the clear")
	}
	got, err := s.Get(sess.ID)
	if err != nil || got == nil || got.Account.Password != "correct horse battery" {
		t.Errorf("round trip failed: %v", err)
	}
}

// What signs someone in is in their browser and nowhere else: the database
// holds neither a session's ID nor its CSRF token.
func TestSessionIDAndCSRFTokenAreNotStored(t *testing.T) {
	s := newTestStore(t)
	single, err := s.Create(AccountSession{Email: "a@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if single.ID == "" || single.CSRFToken == "" || single.CSRFToken == single.ID {
		t.Fatalf("session %+v", single)
	}

	rows, err := s.db.Query(`SELECT id, csrf_token FROM sessions`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var id, csrf string
		if err := rows.Scan(&id, &csrf); err != nil {
			t.Fatal(err)
		}
		n++
		if id == single.ID || strings.Contains(id, single.ID) || csrf != "" {
			t.Errorf("stored id %q csrf %q for session %q", id, csrf, single.ID)
		}
	}
	if n != 1 {
		t.Fatalf("%d rows, want 1", n)
	}

	// The same session, found by its ID, has the same token every time.
	got, err := s.Get(single.ID)
	if err != nil || got == nil || got.CSRFToken != single.CSRFToken || got.ID != single.ID {
		t.Fatalf("Get: %+v, %v", got, err)
	}
	many, err := s.GetMultiple([]string{single.ID})
	if err != nil || len(many) != 1 || many[0].CSRFToken != single.CSRFToken || many[0].ID != single.ID {
		t.Fatalf("GetMultiple: %+v, %v", many, err)
	}
	// What is in the database does not work as an ID.
	var ref string
	if err := s.db.QueryRow(`SELECT id FROM sessions`).Scan(&ref); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ref); got != nil {
		t.Error("the stored name of a session works as its ID")
	}

	// Preferences, last-seen and removal all find it by its ID.
	if err := s.SetPreference(single.ID, "a@example.com", "k", "v"); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.GetPreference(single.ID, "a@example.com", "k"); v != "v" {
		t.Errorf("preference %q", v)
	}
	if err := s.Touch(single.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(single.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.Count(); n != 0 {
		t.Errorf("%d sessions after Delete", n)
	}
}

// Sessions stored the old way, under their own ID, are removed when the
// store is opened; settings that belong to a mail account stay.
func TestSessionsStoredTheOldWayAreRemoved(t *testing.T) {
	path := t.TempDir() + "/sessions.db"
	s, err := NewStore(path, [32]byte{7}, 7, 30)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetAccountSetting("a@example.com", "display_name", "A"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO sessions (id, account_encrypted, csrf_token, created_at, last_seen)
		VALUES ('rawid', x'00', 'rawcsrf', '2026-12-30T00:00:00Z', '2026-12-30T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`PRAGMA user_version = 0`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err = NewStore(path, [32]byte{7}, 7, 30)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if n, _ := s.Count(); n != 0 {
		t.Errorf("%d sessions survived, want 0", n)
	}
	if v, _ := s.AccountSetting("a@example.com", "display_name"); v != "A" {
		t.Errorf("account setting %q, want it kept", v)
	}

	// And only once: sessions made since are kept on the next start.
	if _, err := s.Create(AccountSession{Email: "a@example.com"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = NewStore(path, [32]byte{7}, 7, 30)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := s.Count(); n != 1 {
		t.Errorf("%d sessions after a second start, want 1", n)
	}
}
