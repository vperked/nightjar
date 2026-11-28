package storage

import "database/sql"

type Repair struct {
	ID      int64   `json:"id"`
	TS      float64 `json:"ts"`
	Service string  `json:"check"`
	Action  string  `json:"action"`
	Target  string  `json:"target"`
	OK      bool    `json:"ok"`
	Detail  string  `json:"detail"`
	Output  string  `json:"output"`
	Fixed   bool    `json:"fixed"`
}

func (s *Store) AddRepair(r Repair) int64 {
	db, unlock := s.lock()
	defer unlock()
	if db == nil {
		return 0
	}
	res, err := db.Exec("INSERT INTO repairs (ts, service, action, target, ok, detail, output) VALUES (?, ?, ?, ?, ?, ?, ?)",
		r.TS, r.Service, r.Action, r.Target, r.OK, r.Detail, r.Output)
	if err != nil {
		log.Warn("Repair insert failed", "err", err)
		return 0
	}
	id, _ := res.LastInsertId()
	return id
}

func (s *Store) MarkRepairFixed(id int64) {
	if err := s.tx(func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE repairs SET fixed = 1 WHERE id = ?", id)
		return err
	}); err != nil && err != ErrUnavailable {
		log.Warn("Repair update failed", "err", err)
	}
}

func (s *Store) Repairs(service string, limit int) []Repair {
	db, unlock := s.lock()
	defer unlock()
	out := []Repair{}
	if db == nil {
		return out
	}
	rows, err := db.Query(`SELECT id, ts, service, action, target, ok, detail, output, fixed FROM repairs
		WHERE ? = '' OR service = ? ORDER BY id DESC LIMIT ?`, service, service, limit)
	if err != nil {
		log.Warn("Repair query failed", "err", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var r Repair
		if rows.Scan(&r.ID, &r.TS, &r.Service, &r.Action, &r.Target, &r.OK, &r.Detail, &r.Output, &r.Fixed) == nil {
			out = append(out, r)
		}
	}
	return out
}

func (s *Store) RenameRepairs(oldName, newName string) {
	if err := s.tx(func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE repairs SET service = ? WHERE service = ?", newName, oldName)
		return err
	}); err != nil && err != ErrUnavailable {
		log.Warn("Repair rename failed", "err", err)
	}
}

func (s *Store) PruneRepairs(olderThan float64) {
	if err := s.tx(func(tx *sql.Tx) error {
		_, err := tx.Exec("DELETE FROM repairs WHERE ts < ?", olderThan)
		return err
	}); err != nil && err != ErrUnavailable {
		log.Warn("Repair prune failed", "err", err)
	}
}
