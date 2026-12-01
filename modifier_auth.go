package main

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Usernames belong to the authenticated account, never to character/model data.
// Public registration cannot choose or rename an account to the reserved god name.
func (s *Store) migrateUsernames() error {
	rows, err := s.db.Query(`PRAGMA table_info(users)`)
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var cid, notNull, primary int
		var name, typ string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &primary); err != nil {
			rows.Close()
			return err
		}
		if name == "username" {
			found = true
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if !found {
		if _, err := s.db.Exec(`ALTER TABLE users ADD COLUMN username TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(`UPDATE users SET username=id WHERE username=''`); err != nil {
		return err
	}
	_, err = s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS users_username_unique ON users(username) WHERE username<>''`)
	return err
}

func (s *Store) Username(id string) (string, error) {
	var username string
	err := s.db.QueryRow(`SELECT username FROM users WHERE id=?`, id).Scan(&username)
	return username, err
}

func (s *Store) IsGod(id string) (bool, error) {
	name, err := s.Username(id)
	return err == nil && name == "god", err
}

func (s *Store) authorizeSession(id string, session Session) error {
	name, err := s.Username(id)
	if err != nil {
		return err
	}
	session["username"] = name
	session["modifier_allowed"] = name == "god"
	if name != "god" {
		session["modifier_mode"] = false
	}
	return nil
}

// ProvisionGod is available only to the server operator through the local CLI.
// The random recovery key is returned once; existing god credentials are never reset.
func (s *Store) ProvisionGod() (string, error) {
	var existing string
	err := s.db.QueryRow(`SELECT id FROM users WHERE username='god'`).Scan(&existing)
	if err == nil {
		return "", errors.New("god account already exists; existing recovery key was not changed")
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	id, err := randomID()
	if err != nil {
		return "", err
	}
	token, err := randomToken()
	if err != nil {
		return "", err
	}
	_, err = s.db.Exec(`INSERT INTO users(id,token_hash,username,created_at) VALUES(?,?,?,?)`, id, hashToken(token), "god", time.Now().Unix())
	if err != nil {
		return "", fmt.Errorf("create reserved god account: %w", err)
	}
	return token, nil
}
