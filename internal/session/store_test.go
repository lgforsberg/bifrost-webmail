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
	if err := s.db.QueryRow("SELECT account_encrypted FROM sessions WHERE id = ?", sess.ID).Scan(&blob); err != nil {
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
