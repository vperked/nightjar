package storage

import (
	"database/sql"
	"errors"

	"nightjar/internal/storage/record"
)

type UpdateTarget = record.UpdateTarget

func (s *Store) UpdateTargets() []UpdateTarget {
	db, unlock := s.lock()
	defer unlock()
	if db == nil {
		return nil
	}
	rows, err := s.db.Query("SELECT id, spec, state FROM update_targets ORDER BY position, id")
	if err != nil {
		log.Warn("Update targets query failed", "err", err)
		return nil
	}
	defer rows.Close()
	var out []UpdateTarget
	for rows.Next() {
		var t UpdateTarget
		if rows.Scan(&t.ID, &t.Spec, &t.State) == nil {
			out = append(out, t)
		}
	}
	return out
}

func (s *Store) SaveUpdateTarget(id string, spec []byte) error {
	return s.tx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO update_targets (id, position, spec)
			VALUES (?, (SELECT COALESCE(MAX(position), 0) + 1 FROM update_targets), ?)
			ON CONFLICT(id) DO UPDATE SET spec = excluded.spec`, id, spec)
		return err
	})
}

func (s *Store) SaveUpdateState(id string, state []byte) error {
	return s.tx(func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE update_targets SET state = ? WHERE id = ?", state, id)
		return err
	})
}

func (s *Store) DeleteUpdateTarget(id string) error {
	return s.tx(func(tx *sql.Tx) error {
		_, err := tx.Exec("DELETE FROM update_targets WHERE id = ?", id)
		return err
	})
}

func (s *Store) Meta(key string) string {
	v, _ := s.MetaValue(key)
	return v
}

func (s *Store) MetaValue(key string) (string, error) {
	db, unlock := s.lock()
	defer unlock()
	if db == nil {
		return "", ErrUnavailable
	}
	var v string
	if err := db.QueryRow("SELECT value FROM meta WHERE key = ?", key).Scan(&v); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	return v, nil
}

func (s *Store) SetMeta(key, value string) error {
	return s.tx(func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", key, value)
		return err
	})
}
