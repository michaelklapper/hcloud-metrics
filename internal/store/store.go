// Package store keeps metric samples, server lifecycles and point-in-time
// snapshots in a local SQLite file, so history outlives deleted servers and
// Hetzner's 30-day retention.
package store

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/hetzner"
	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

// Store is an open metrics database.
type Store struct{ db *sql.DB }

// Open opens (and creates) the database at path in WAL mode with a busy
// timeout, so a scheduled sync and an interactive read can overlap.
func Open(path string) (*Store, error) {
	dsn := "file:" + (&url.URL{Path: path}).EscapedPath() +
		"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	if err := migrate(db); err != nil {
		return nil, errors.Join(fmt.Errorf("init %s: %w", path, err), db.Close())
	}
	return &Store{db: db}, nil
}

// schemaVersion is the user_version a current database carries.
const schemaVersion = 2

// migrate creates missing tables and upgrades older databases in place.
func migrate(db *sql.DB) error {
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	if v == 1 {
		// version 1 had no labels_seen column and no server_specs table
		if _, err := db.Exec(`ALTER TABLE servers ADD COLUMN labels_seen TEXT NOT NULL DEFAULT '{}'`); err != nil {
			return err
		}
	}
	if _, err := db.Exec(schema); err != nil {
		return err
	}
	if v == 1 {
		if _, err := db.Exec(`
			UPDATE servers SET labels_seen = (
				SELECT COALESCE(json_group_object(key, json_array(value)), '{}') FROM json_each(servers.labels));
			INSERT OR IGNORE INTO server_specs (project, server_id, since, cores)
				SELECT project, id, first_seen, cores FROM servers;`); err != nil {
			return fmt.Errorf("migrate to version 2: %w", err)
		}
	}
	_, err := db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion))
	return err
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// ServerRow is a server as recorded over time.
type ServerRow struct {
	ID                  int64
	Name                string
	Labels              map[string]string   // as last seen
	LabelsSeen          map[string][]string // every value each label had, oldest first
	Cores               int                 // as last seen
	Specs               []Spec              // server type history, oldest first
	FirstSeen, LastSeen time.Time
	DeletedAt           *time.Time
}

// Spec is the server type a server had from Since on.
type Spec struct {
	Since time.Time
	Cores int
	Type  string
}

// CoresAt is the vCPU count the server had at t (the oldest known count for
// times before the first record).
func (r ServerRow) CoresAt(t time.Time) int {
	cores := r.Cores
	for i, sp := range r.Specs {
		if i == 0 || !sp.Since.After(t) {
			cores = sp.Cores
		}
	}
	return max(cores, 1)
}

// SnapshotRow is one point-in-time value (traffic counter, storage usage).
type SnapshotRow struct {
	Kind, Resource, Metric string
	TS                     time.Time
	Value                  float64
}

// UpsertServers records servers seen at seenAt. first_seen is the server's
// creation time at Hetzner (or seenAt if unknown); last_seen is seenAt.
func (s *Store) UpsertServers(project string, servers []hetzner.Server, seenAt time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // no-op after Commit
	stmt, err := tx.Prepare(`
		INSERT INTO servers (project, id, name, labels, labels_seen, cores, first_seen, last_seen)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (project, id) DO UPDATE SET
			name = excluded.name, labels = excluded.labels, labels_seen = excluded.labels_seen, cores = excluded.cores,
			first_seen = MIN(first_seen, excluded.first_seen),
			last_seen  = MAX(last_seen, excluded.last_seen),
			deleted_at = NULL`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	ts := seenAt.Unix()
	for _, sv := range servers {
		labels, _ := json.Marshal(sv.Labels)
		cores := max(sv.Cores, 1)
		first := ts // Hetzner's creation time when known, so a first sync does not look like a rotation
		if !sv.Created.IsZero() && sv.Created.Before(seenAt) {
			first = sv.Created.Unix()
		}
		seen, err := mergeSeen(tx, project, sv.ID, sv.Labels)
		if err != nil {
			return err
		}
		if _, err := stmt.Exec(project, sv.ID, sv.Name, string(labels), seen, cores, first, ts); err != nil {
			return fmt.Errorf("upsert server %d: %w", sv.ID, err)
		}
		if err := recordSpec(tx, project, sv.ID, first, ts, cores, sv.Type); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// mergeSeen adds the current label values to what the server carried before.
func mergeSeen(tx *sql.Tx, project string, id int64, labels map[string]string) (string, error) {
	var raw string
	err := tx.QueryRow(`SELECT labels_seen FROM servers WHERE project = ? AND id = ?`, project, id).Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	seen := map[string][]string{}
	_ = json.Unmarshal([]byte(raw), &seen)
	for k, v := range labels {
		if !slices.Contains(seen[k], v) {
			seen[k] = append(seen[k], v)
		}
	}
	b, _ := json.Marshal(seen)
	return string(b), nil
}

// recordSpec adds a server_specs row when the server is new (since its
// creation) or its type changed (since now: a resize happens while the server
// is off, between two syncs).
func recordSpec(tx *sql.Tx, project string, id, created, now int64, cores int, typ string) error {
	var lastCores int
	var lastType string
	err := tx.QueryRow(`SELECT cores, server_type FROM server_specs WHERE project = ? AND server_id = ? ORDER BY since DESC LIMIT 1`,
		project, id).Scan(&lastCores, &lastType)
	since := now
	switch {
	case errors.Is(err, sql.ErrNoRows):
		since = created
	case err != nil:
		return err
	case lastCores == cores && (lastType == typ || typ == ""):
		return nil
	case lastCores == cores && lastType == "":
		// a version 1 row without the type name: fill it in, not a resize
		_, err := tx.Exec(`UPDATE server_specs SET server_type = ? WHERE project = ? AND server_id = ? AND server_type = ''`, typ, project, id)
		return err
	}
	_, err = tx.Exec(`INSERT OR REPLACE INTO server_specs (project, server_id, since, cores, server_type) VALUES (?, ?, ?, ?, ?)`,
		project, id, since, cores, typ)
	return err
}

// MarkDeleted stamps deleted_at on the project's servers that are not in
// liveIDs and are not already marked.
func (s *Store) MarkDeleted(project string, liveIDs []int64, at time.Time) error {
	live, _ := json.Marshal(liveIDs)
	_, err := s.db.Exec(`
		UPDATE servers SET deleted_at = ?
		WHERE project = ? AND deleted_at IS NULL
		  AND id NOT IN (SELECT value FROM json_each(?))`,
		at.Unix(), project, string(live))
	return err
}

// InsertSeries stores samples; ones already stored are skipped. It returns
// the number of new rows.
func (s *Store) InsertSeries(project string, serverID int64, series hetzner.Series) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }() // no-op after Commit
	stmt, err := tx.Prepare(`INSERT OR IGNORE INTO samples (project, server_id, series, ts, value) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	n := 0
	for name, samples := range series {
		for _, smp := range samples {
			res, err := stmt.Exec(project, serverID, name, smp.TS.Unix(), smp.Value)
			if err != nil {
				return 0, fmt.Errorf("insert sample: %w", err)
			}
			c, _ := res.RowsAffected()
			n += int(c)
		}
	}
	return n, tx.Commit()
}

// LastSample is the newest stored sample time for a server.
func (s *Store) LastSample(project string, serverID int64) (time.Time, bool, error) {
	var ts sql.NullInt64
	err := s.db.QueryRow(`SELECT MAX(ts) FROM samples WHERE project = ? AND server_id = ?`, project, serverID).Scan(&ts)
	if err != nil || !ts.Valid {
		return time.Time{}, false, err
	}
	return time.Unix(ts.Int64, 0).UTC(), true, nil
}

// InsertSnapshot records one point-in-time value; a repeat of the same key is ignored.
func (s *Store) InsertSnapshot(project, kind, resource, metric string, ts time.Time, value float64) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO snapshots (project, kind, resource, metric, ts, value) VALUES (?, ?, ?, ?, ?, ?)`,
		project, kind, resource, metric, ts.Unix(), value)
	return err
}

// Snapshots returns the project's snapshots of one kind in [from, to], oldest first.
func (s *Store) Snapshots(project, kind string, from, to time.Time) ([]SnapshotRow, error) {
	rows, err := s.db.Query(`
		SELECT kind, resource, metric, ts, value FROM snapshots
		WHERE project = ? AND kind = ? AND ts BETWEEN ? AND ?
		ORDER BY ts, resource, metric`, project, kind, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SnapshotRow
	for rows.Next() {
		var r SnapshotRow
		var ts int64
		if err := rows.Scan(&r.Kind, &r.Resource, &r.Metric, &ts, &r.Value); err != nil {
			return nil, err
		}
		r.TS = time.Unix(ts, 0).UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

// Servers returns the project's servers that existed at any point in [from, to].
func (s *Store) Servers(project string, from, to time.Time) ([]ServerRow, error) {
	rows, err := s.db.Query(`
		SELECT id, name, labels, labels_seen, cores, first_seen, last_seen, deleted_at FROM servers
		WHERE project = ? AND first_seen <= ? AND (deleted_at IS NULL OR deleted_at >= ?)
		ORDER BY first_seen, id`, project, to.Unix(), from.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ServerRow
	for rows.Next() {
		var r ServerRow
		var labels, seen string
		var first, last int64
		var del sql.NullInt64
		if err := rows.Scan(&r.ID, &r.Name, &labels, &seen, &r.Cores, &first, &last, &del); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(labels), &r.Labels)
		_ = json.Unmarshal([]byte(seen), &r.LabelsSeen)
		r.FirstSeen, r.LastSeen = time.Unix(first, 0).UTC(), time.Unix(last, 0).UTC()
		if del.Valid {
			d := time.Unix(del.Int64, 0).UTC()
			r.DeletedAt = &d
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil { // before the next query on the same connection
		return nil, err
	}
	for i := range out {
		if out[i].Specs, err = s.specs(project, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) specs(project string, id int64) ([]Spec, error) {
	rows, err := s.db.Query(`SELECT since, cores, server_type FROM server_specs WHERE project = ? AND server_id = ? ORDER BY since`, project, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Spec
	for rows.Next() {
		var sp Spec
		var since int64
		if err := rows.Scan(&since, &sp.Cores, &sp.Type); err != nil {
			return nil, err
		}
		sp.Since = time.Unix(since, 0).UTC()
		out = append(out, sp)
	}
	return out, rows.Err()
}

// Samples returns one series of one server in [from, to], oldest first.
func (s *Store) Samples(project string, serverID int64, series string, from, to time.Time) ([]hetzner.Sample, error) {
	rows, err := s.db.Query(`
		SELECT ts, value FROM samples
		WHERE project = ? AND server_id = ? AND series = ? AND ts BETWEEN ? AND ?
		ORDER BY ts`, project, serverID, series, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []hetzner.Sample
	for rows.Next() {
		var ts int64
		var v float64
		if err := rows.Scan(&ts, &v); err != nil {
			return nil, err
		}
		out = append(out, hetzner.Sample{TS: time.Unix(ts, 0).UTC(), Value: v})
	}
	return out, rows.Err()
}

// ProjectUsage is how much one project holds in the database.
type ProjectUsage struct {
	Project        string    `json:"project"`
	Servers        int       `json:"servers"`
	Samples        int       `json:"samples"`
	RecentSamples  int       `json:"recent_samples"` // since the time given to Usage
	Snapshots      int       `json:"snapshots"`
	Oldest, Newest time.Time `json:"-"`
}

// Usage counts rows per project, oldest first by project name; RecentSamples
// counts samples at or after since.
func (s *Store) Usage(since time.Time) ([]ProjectUsage, error) {
	byName := map[string]*ProjectUsage{}
	get := func(p string) *ProjectUsage {
		if byName[p] == nil {
			byName[p] = &ProjectUsage{Project: p}
		}
		return byName[p]
	}
	rows, err := s.db.Query(`SELECT project, COUNT(*), MIN(ts), MAX(ts), SUM(ts >= ?) FROM samples GROUP BY project`, since.Unix())
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var p string
		var n, recent int
		var oldest, newest int64
		if err := rows.Scan(&p, &n, &oldest, &newest, &recent); err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		u := get(p)
		u.Samples, u.RecentSamples = n, recent
		u.Oldest, u.Newest = time.Unix(oldest, 0).UTC(), time.Unix(newest, 0).UTC()
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for _, c := range []struct {
		query string
		set   func(*ProjectUsage, int)
	}{
		{`SELECT project, COUNT(*) FROM servers GROUP BY project`, func(u *ProjectUsage, n int) { u.Servers = n }},
		{`SELECT project, COUNT(*) FROM snapshots GROUP BY project`, func(u *ProjectUsage, n int) { u.Snapshots = n }},
	} {
		rows, err := s.db.Query(c.query)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var p string
			var n int
			if err := rows.Scan(&p, &n); err != nil {
				return nil, errors.Join(err, rows.Close())
			}
			c.set(get(p), n)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
	}
	out := make([]ProjectUsage, 0, len(byName))
	for _, u := range byName {
		out = append(out, *u)
	}
	slices.SortFunc(out, func(a, b ProjectUsage) int { return strings.Compare(a.Project, b.Project) })
	return out, nil
}

// Prune deletes samples and snapshots older than before; it returns the rows removed.
func (s *Store) Prune(before time.Time) (int64, error) {
	var total int64
	for _, query := range []string{
		`DELETE FROM samples WHERE ts < ?`,
		`DELETE FROM snapshots WHERE ts < ?`,
	} {
		res, err := s.db.Exec(query, before.Unix())
		if err != nil {
			return total, fmt.Errorf("prune: %w", err)
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}
