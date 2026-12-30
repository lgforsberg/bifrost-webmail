package session

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/nacl/secretbox"
	_ "modernc.org/sqlite"
)

const (
	nonceSize  = 24
	tokenBytes = 32

	// maxAccounts bounds how many accounts one browser can be signed in to.
	maxAccounts = 16
)

type Store struct {
	db              *sql.DB
	key             [32]byte
	mu              sync.RWMutex
	idleTimeoutDays int
	absTimeoutDays  int
}

// Session is the composite view assembled by the auth layer from multiple
// SingleSession rows. Templates and page handlers consume this type unchanged.
type Session struct {
	ID         string
	Accounts   []AccountSession
	ActiveIdx  int
	SessionIDs []string // parallel to Accounts; maps index to DB session ID
	CreatedAt  time.Time
	LastSeen   time.Time
	CSRFToken  string
}

// SingleSession represents one row in the sessions table (one account).
type SingleSession struct {
	ID        string
	Account   AccountSession
	CSRFToken string
	CreatedAt time.Time
	LastSeen  time.Time
}

type AccountSession struct {
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	IMAPHost    string `json:"imap_host"`
	IMAPPort    int    `json:"imap_port"`
	IMAPEncrypt string `json:"imap_encrypt"`
	SMTPHost    string `json:"smtp_host"`
	SMTPPort    int    `json:"smtp_port"`
	SMTPEncrypt string `json:"smtp_encrypt"`
	Username    string `json:"username"`
	Password    string `json:"password"`
}

func NewStore(dbPath string, key [32]byte, idleTimeoutDays, absTimeoutDays int) (*Store, error) {
	// The driver (modernc.org/sqlite) takes its settings as _pragma values,
	// applied to every connection in the pool. A waiting writer and WAL let
	// the read and the write that every request makes overlap with another
	// request's; without them one of the two fails at once.
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, fmt.Errorf("opening session db: %w", err)
	}
	if err := checkPragmas(db); err != nil {
		db.Close()
		return nil, err
	}

	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}

	if idleTimeoutDays <= 0 {
		idleTimeoutDays = 7
	}
	if absTimeoutDays <= 0 {
		absTimeoutDays = 30
	}

	s := &Store{db: db, key: key, idleTimeoutDays: idleTimeoutDays, absTimeoutDays: absTimeoutDays}
	go s.cleanupLoop()
	return s, nil
}

// checkPragmas fails startup if the connection settings did not take, which
// is what happens, silently, when a driver does not know the DSN's spelling.
func checkPragmas(db *sql.DB) error {
	var mode string
	var busy, fk int
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		return fmt.Errorf("reading journal_mode: %w", err)
	}
	if err := db.QueryRow("PRAGMA busy_timeout").Scan(&busy); err != nil {
		return fmt.Errorf("reading busy_timeout: %w", err)
	}
	if err := db.QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil {
		return fmt.Errorf("reading foreign_keys: %w", err)
	}
	// An in-memory database (tests) reports "memory" and cannot use WAL.
	if (!strings.EqualFold(mode, "wal") && !strings.EqualFold(mode, "memory")) || busy < 1000 || fk != 1 {
		return fmt.Errorf("session db settings did not apply: journal_mode=%s busy_timeout=%d foreign_keys=%d", mode, busy, fk)
	}
	return nil
}

// schemaVersion is bumped when stored sessions stop being readable.
//
//	1: sessions are stored under a keyed hash of their ID, and the CSRF
//	   token is derived from the ID instead of being stored. Sessions from
//	   before are removed, so everyone signs in once more.
const schemaVersion = 1

func migrate(db *sql.DB) error {
	if err := createTables(db); err != nil {
		return err
	}
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("reading the session db version: %w", err)
	}
	if version >= schemaVersion {
		return nil
	}
	// Rows written before version 1 are keyed by the session ID itself:
	// anyone who could read the file could use them. They are not kept.
	if _, err := db.Exec(`DELETE FROM preferences; DELETE FROM sessions;`); err != nil {
		return fmt.Errorf("removing sessions stored the old way: %w", err)
	}
	if _, err := db.Exec(fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)); err != nil {
		return fmt.Errorf("recording the session db version: %w", err)
	}
	return nil
}

func createTables(db *sql.DB) error {
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS sessions (
			id TEXT PRIMARY KEY,
			account_encrypted BLOB NOT NULL,
			csrf_token TEXT NOT NULL,
			created_at TEXT NOT NULL,
			last_seen TEXT NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_sessions_last_seen ON sessions(last_seen);

		CREATE TABLE IF NOT EXISTS preferences (
			session_id TEXT NOT NULL,
			account_email TEXT NOT NULL,
			key TEXT NOT NULL,
			value TEXT NOT NULL,
			PRIMARY KEY (session_id, account_email, key),
			FOREIGN KEY (session_id) REFERENCES sessions(id) ON DELETE CASCADE
		);

		CREATE TABLE IF NOT EXISTS account_settings (
			account_email TEXT NOT NULL,
			key TEXT NOT NULL,
			value TEXT NOT NULL,
			PRIMARY KEY (account_email, key)
		);
	`)
	return err
}

// Create inserts a single-account session row and returns it.
func (s *Store) Create(acct AccountSession) (*SingleSession, error) {
	id, err := generateToken()
	if err != nil {
		return nil, err
	}
	encrypted, err := s.encryptAccount(acct)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	_, err = s.db.Exec(
		`INSERT INTO sessions (id, account_encrypted, csrf_token, created_at, last_seen)
		 VALUES (?, ?, ?, ?, ?)`,
		s.ref(id), encrypted, "", now.Format(time.RFC3339), now.Format(time.RFC3339),
	)
	if err != nil {
		return nil, fmt.Errorf("inserting session: %w", err)
	}

	return &SingleSession{
		ID:        id,
		Account:   acct,
		CSRFToken: s.csrfFor(id),
		CreatedAt: now,
		LastSeen:  now,
	}, nil
}

// ref is the name a session is stored under: a keyed hash of its ID. The
// ID itself is only ever in the browser's cookie, so a copy of the
// database (a backup, a stray file) holds nothing that signs anyone in.
func (s *Store) ref(id string) string {
	mac := hmac.New(sha256.New, s.key[:])
	mac.Write([]byte("session\n" + id))
	return hex.EncodeToString(mac.Sum(nil))
}

// csrfFor is a session's CSRF token, derived from its ID, so that it too
// is in no file.
func (s *Store) csrfFor(id string) string {
	mac := hmac.New(sha256.New, s.key[:])
	mac.Write([]byte("csrf\n" + id))
	return hex.EncodeToString(mac.Sum(nil))
}

// Get retrieves a single session by ID, returning nil if expired or not found.
func (s *Store) Get(id string) (*SingleSession, error) {
	var (
		encrypted  []byte
		createdStr string
		lastStr    string
	)
	err := s.db.QueryRow(
		`SELECT account_encrypted, created_at, last_seen
		 FROM sessions WHERE id = ?`, s.ref(id),
	).Scan(&encrypted, &createdStr, &lastStr)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("querying session: %w", err)
	}

	acct, err := s.decryptAccount(encrypted)
	if err != nil {
		return nil, err
	}

	created, _ := time.Parse(time.RFC3339, createdStr)
	lastSeen, _ := time.Parse(time.RFC3339, lastStr)

	now := time.Now().UTC()
	idleCutoff := now.Add(-time.Duration(s.idleTimeoutDays) * 24 * time.Hour)
	absCutoff := now.Add(-time.Duration(s.absTimeoutDays) * 24 * time.Hour)

	if lastSeen.Before(idleCutoff) || created.Before(absCutoff) {
		s.Delete(id)
		return nil, nil
	}

	return &SingleSession{
		ID:        id,
		Account:   *acct,
		CSRFToken: s.csrfFor(id),
		CreatedAt: created,
		LastSeen:  lastSeen,
	}, nil
}

// GetMultiple retrieves multiple sessions by ID in a single query.
// Expired and missing sessions are silently filtered; input order is preserved.
func (s *Store) GetMultiple(ids []string) ([]*SingleSession, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	// A cookie holds one ID per signed-in account. More than a handful is
	// not something the application wrote.
	if len(ids) > maxAccounts {
		ids = ids[:maxAccounts]
	}
	// The same ID twice is still one account.
	seen := make(map[string]bool, len(ids))
	unique := ids[:0:0]
	for _, id := range ids {
		if id != "" && !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	if ids = unique; len(ids) == 0 {
		return nil, nil
	}

	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	// Rows are stored under a hash of the ID; idOf leads back from one.
	idOf := make(map[string]string, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		ref := s.ref(id)
		args[i] = ref
		idOf[ref] = id
	}

	query := `SELECT id, account_encrypted, created_at, last_seen
	          FROM sessions WHERE id IN (` + strings.Join(placeholders, ",") + `)`

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("querying sessions: %w", err)
	}
	defer rows.Close()

	now := time.Now().UTC()
	idleCutoff := now.Add(-time.Duration(s.idleTimeoutDays) * 24 * time.Hour)
	absCutoff := now.Add(-time.Duration(s.absTimeoutDays) * 24 * time.Hour)

	byID := make(map[string]*SingleSession, len(ids))
	var expired []string

	for rows.Next() {
		var (
			rowRef     string
			encrypted  []byte
			createdStr string
			lastStr    string
		)
		if err := rows.Scan(&rowRef, &encrypted, &createdStr, &lastStr); err != nil {
			continue
		}
		rowID, ok := idOf[rowRef]
		if !ok {
			continue
		}

		created, _ := time.Parse(time.RFC3339, createdStr)
		lastSeen, _ := time.Parse(time.RFC3339, lastStr)

		if lastSeen.Before(idleCutoff) || created.Before(absCutoff) {
			expired = append(expired, rowID)
			continue
		}

		acct, err := s.decryptAccount(encrypted)
		if err != nil {
			continue
		}

		byID[rowID] = &SingleSession{
			ID:        rowID,
			Account:   *acct,
			CSRFToken: s.csrfFor(rowID),
			CreatedAt: created,
			LastSeen:  lastSeen,
		}
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading sessions: %w", err)
	}
	rows.Close()

	for _, id := range expired {
		s.Delete(id)
	}

	var result []*SingleSession
	for _, id := range ids {
		if sess, ok := byID[id]; ok {
			result = append(result, sess)
		}
	}
	return result, nil
}

// Touch updates the last_seen timestamp for a single session.
func (s *Store) Touch(id string) error {
	_, err := s.db.Exec(
		`UPDATE sessions SET last_seen = ? WHERE id = ?`,
		time.Now().UTC().Format(time.RFC3339), s.ref(id),
	)
	return err
}

// TouchMultiple updates last_seen for all given session IDs in one query.
func (s *Store) TouchMultiple(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if len(ids) == 1 {
		return s.Touch(ids[0])
	}

	placeholders := make([]string, len(ids))
	args := []any{time.Now().UTC().Format(time.RFC3339)}
	for i, id := range ids {
		placeholders[i] = "?"
		args = append(args, s.ref(id))
	}

	_, err := s.db.Exec(
		`UPDATE sessions SET last_seen = ? WHERE id IN (`+strings.Join(placeholders, ",")+`)`,
		args...,
	)
	return err
}

func (s *Store) Delete(id string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE id = ?`, s.ref(id))
	return err
}

// Count returns how many sessions are stored.
func (s *Store) Count() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n)
	return n, err
}

func (s *Store) Close() error {
	return s.db.Close()
}

// SetPreference stores a per-account preference.
func (s *Store) SetPreference(sessionID, email, key, value string) error {
	_, err := s.db.Exec(
		`INSERT OR REPLACE INTO preferences (session_id, account_email, key, value)
		 VALUES (?, ?, ?, ?)`,
		s.ref(sessionID), email, key, value,
	)
	return err
}

// GetPreference retrieves a per-account preference.
func (s *Store) GetPreference(sessionID, email, key string) (string, error) {
	var value string
	err := s.db.QueryRow(
		`SELECT value FROM preferences WHERE session_id = ? AND account_email = ? AND key = ?`,
		s.ref(sessionID), email, key,
	).Scan(&value)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return value, err
}

// AccountSetting returns a setting that belongs to a mail account rather
// than to one sign-in, such as the name its mail is sent under. It outlives
// sessions. A setting never made is "".
func (s *Store) AccountSetting(email, key string) (string, error) {
	var value string
	err := s.db.QueryRow(
		`SELECT value FROM account_settings WHERE account_email = ? AND key = ?`,
		strings.ToLower(email), key,
	).Scan(&value)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return value, err
}

// SetAccountSetting stores a setting for a mail account; "" removes it.
func (s *Store) SetAccountSetting(email, key, value string) error {
	email = strings.ToLower(email)
	if value == "" {
		_, err := s.db.Exec(`DELETE FROM account_settings WHERE account_email = ? AND key = ?`, email, key)
		return err
	}
	_, err := s.db.Exec(
		`INSERT INTO account_settings (account_email, key, value) VALUES (?, ?, ?)
		 ON CONFLICT (account_email, key) DO UPDATE SET value = excluded.value`,
		email, key, value,
	)
	return err
}

func (s *Store) cleanupLoop() {
	ticker := time.NewTicker(1 * time.Hour)
	defer ticker.Stop()
	for range ticker.C {
		s.cleanup()
	}
}

func (s *Store) cleanup() {
	now := time.Now().UTC()
	idleCutoff := now.Add(-time.Duration(s.idleTimeoutDays) * 24 * time.Hour)
	absCutoff := now.Add(-time.Duration(s.absTimeoutDays) * 24 * time.Hour)
	s.db.Exec(
		`DELETE FROM sessions WHERE last_seen < ? OR created_at < ?`,
		idleCutoff.Format(time.RFC3339),
		absCutoff.Format(time.RFC3339),
	)
}

func (s *Store) encryptAccount(acct AccountSession) ([]byte, error) {
	plaintext, err := json.Marshal(acct)
	if err != nil {
		return nil, fmt.Errorf("marshaling account: %w", err)
	}

	var nonce [nonceSize]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, fmt.Errorf("generating nonce: %w", err)
	}

	encrypted := secretbox.Seal(nonce[:], plaintext, &nonce, &s.key)
	return encrypted, nil
}

func (s *Store) decryptAccount(data []byte) (*AccountSession, error) {
	if len(data) < nonceSize {
		return nil, fmt.Errorf("encrypted data too short")
	}

	var nonce [nonceSize]byte
	copy(nonce[:], data[:nonceSize])

	plaintext, ok := secretbox.Open(nil, data[nonceSize:], &nonce, &s.key)
	if !ok {
		return nil, fmt.Errorf("decryption failed (wrong key?)")
	}

	var acct AccountSession
	if err := json.Unmarshal(plaintext, &acct); err != nil {
		return nil, fmt.Errorf("unmarshaling account: %w", err)
	}
	return &acct, nil
}

func generateToken() (string, error) {
	b := make([]byte, tokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generating random token: %w", err)
	}
	return hex.EncodeToString(b), nil
}
