package main

import (
	"bufio"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

func openStore(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	const schema = `
CREATE TABLE IF NOT EXISTS users (
  id TEXT PRIMARY KEY,
  token_hash TEXT NOT NULL UNIQUE,
  username TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
  user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  state_json BLOB NOT NULL,
  last_modified REAL NOT NULL
);
CREATE INDEX IF NOT EXISTS sessions_last_modified_idx ON sessions(last_modified);
`
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	st := &Store{db: db}
	if err := st.migrateUsernames(); err != nil {
		db.Close()
		return nil, err
	}
	if err := st.importLegacy(); err != nil {
		db.Close()
		return nil, err
	}
	return st, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Registration is explicit. Credentials are cryptographically random recovery
// tokens; only their SHA-256 digests are stored in SQLite.
func (s *Store) Register() (userID, token string, err error) {
	for attempts := 0; attempts < 3; attempts++ {
		userID, err = randomID()
		if err != nil {
			return "", "", err
		}
		token, err = randomToken()
		if err != nil {
			return "", "", err
		}
		_, err = s.db.Exec(`INSERT INTO users(id, token_hash, username, created_at) VALUES(?,?,?,?)`, userID, hashToken(token), userID, time.Now().Unix())
		if err == nil {
			return userID, token, nil
		}
		if !strings.Contains(strings.ToLower(err.Error()), "unique") {
			return "", "", err
		}
	}
	return "", "", errors.New("could not generate unique account credentials")
}

func (s *Store) Authenticate(token string) (string, error) {
	if len(token) == 0 || len(token) > 128 {
		return "", sql.ErrNoRows
	}
	var id string
	err := s.db.QueryRow(`SELECT id FROM users WHERE token_hash=?`, hashToken(token)).Scan(&id)
	return id, err
}

func (s *Store) GetSession(userID string) (Session, error) {
	var raw []byte
	if err := s.db.QueryRow(`SELECT state_json FROM sessions WHERE user_id=?`, userID).Scan(&raw); err != nil {
		return nil, err
	}
	var session Session
	if err := json.Unmarshal(raw, &session); err != nil {
		return nil, fmt.Errorf("decode stored session: %w", err)
	}
	if err := s.authorizeSession(userID, session); err != nil {
		return nil, err
	}
	return session, nil
}

func (s *Store) SaveSession(userID string, session Session) error {
	if session == nil {
		return errors.New("cannot save empty session")
	}
	if err := s.authorizeSession(userID, session); err != nil {
		return err
	}
	session["player_id"] = userID
	modified := timestamp()
	session["last_modified"] = modified
	body, err := json.Marshal(session)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO sessions(user_id,state_json,last_modified) VALUES(?,?,?)
ON CONFLICT(user_id) DO UPDATE SET state_json=excluded.state_json,last_modified=excluded.last_modified`, userID, body, modified)
	return err
}

func (s *Store) importLegacy() error {
	root := "game_data/sessions"
	entries, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	imported := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		base := filepath.Join(root, entry.Name())
		if info, e := os.Lstat(base); e != nil || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		meta, e := readJSONObject(filepath.Join(base, "meta.json"))
		if e != nil {
			continue
		}
		legacyID := stringValue(meta["player_id"])
		if legacyID == "" {
			legacyID = entry.Name()
		}
		if e := s.importLegacySession(legacyID, meta, filepath.Join(base, "internal_history.jsonl"), filepath.Join(base, "display_history.jsonl")); e != nil {
			log.Printf("legacy session import (%s): %v", entry.Name(), e)
			continue
		}
		imported++
	}
	// Older Python deployments stored every account in one root JSON object.
	f, err := os.Open("game_data.json")
	if err == nil {
		dec := json.NewDecoder(f)
		if tok, e := dec.Token(); e == nil && tok == json.Delim('{') {
			for dec.More() {
				keyToken, e := dec.Token()
				if e != nil {
					break
				}
				legacyID, ok := keyToken.(string)
				if !ok {
					var discard any
					_ = dec.Decode(&discard)
					continue
				}
				var session map[string]any
				if e := dec.Decode(&session); e != nil {
					log.Printf("legacy JSON import (%s): %v", legacyID, e)
					break
				}
				if session == nil {
					continue
				}
				if e := s.importLegacySession(legacyID, session, "", ""); e != nil {
					log.Printf("legacy JSON import (%s): %v", legacyID, e)
					continue
				}
				imported++
			}
		}
		_ = f.Close()
	}
	if imported > 0 {
		log.Printf("Imported %d legacy player session(s); legacy files were left untouched", imported)
	}
	return nil
}

func readJSONObject(path string) (map[string]any, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var v map[string]any
	err = json.Unmarshal(b, &v)
	return v, err
}

func readJSONLines(path string) ([]any, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return []any{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := make([]any, 0)
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 64*1024), 64*1024*1024)
	for scan.Scan() {
		line := scan.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		var item any
		if err := json.Unmarshal(line, &item); err != nil {
			continue
		}
		out = append(out, item)
	}
	return out, scan.Err()
}

func (s *Store) importLegacySession(legacyID string, meta map[string]any, internalPath, displayPath string) error {
	if strings.TrimSpace(legacyID) == "" {
		return errors.New("empty legacy player id")
	}
	legacyIDHash := sha256.Sum256([]byte("legacy-user:" + legacyID))
	userID := hex.EncodeToString(legacyIDHash[:16])
	_, err := s.db.Exec(`INSERT OR IGNORE INTO users(id,token_hash,username,created_at) VALUES(?,?,?,?)`, userID, hashToken(legacyID), userID, time.Now().Unix())
	if err != nil {
		return err
	}
	state := cloneMap(meta)
	if internalPath != "" {
		history, e := readJSONLines(internalPath)
		if e != nil && !errors.Is(e, io.EOF) {
			return e
		}
		state["internal_history"] = history
	}
	if displayPath != "" {
		history, e := readJSONLines(displayPath)
		if e != nil && !errors.Is(e, io.EOF) {
			return e
		}
		state["display_history"] = history
	}
	if _, ok := state["internal_history"]; !ok {
		state["internal_history"] = []any{}
	}
	if _, ok := state["display_history"]; !ok {
		state["display_history"] = []any{}
	}
	state["player_id"] = userID
	body, err := json.Marshal(state)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT OR IGNORE INTO sessions(user_id,state_json,last_modified) VALUES(?,?,?)`, userID, body, timestamp())
	return err
}
