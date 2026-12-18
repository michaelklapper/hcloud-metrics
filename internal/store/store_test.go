package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/hetzner"
)

var t0 = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func day(n int) time.Time { return t0.Add(time.Duration(n) * 24 * time.Hour) }

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "metrics.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func samples(ts ...time.Time) hetzner.Series {
	var out []hetzner.Sample
	for i, x := range ts {
		out = append(out, hetzner.Sample{TS: x, Value: float64(i + 1)})
	}
	return hetzner.Series{"cpu": out}
}

func TestInsertSeriesIdempotent(t *testing.T) {
	s := open(t)
	ser := samples(t0, t0.Add(time.Minute), t0.Add(2*time.Minute))
	n, err := s.InsertSeries("p", 1, ser)
	if err != nil || n != 3 {
		t.Fatalf("first insert = %d, %v; want 3", n, err)
	}
	n, err = s.InsertSeries("p", 1, ser)
	if err != nil || n != 0 {
		t.Fatalf("second insert = %d, %v; want 0", n, err)
	}
	got, err := s.Samples("p", 1, "cpu", t0, t0.Add(time.Hour))
	if err != nil || len(got) != 3 || got[2].Value != 3 {
		t.Fatalf("Samples = %+v, %v", got, err)
	}
}

func TestLastSample(t *testing.T) {
	s := open(t)
	if _, ok, err := s.LastSample("p", 1); ok || err != nil {
		t.Fatalf("empty: ok=%v err=%v", ok, err)
	}
	s.InsertSeries("p", 1, samples(t0, t0.Add(5*time.Minute)))
	s.InsertSeries("p", 2, samples(t0.Add(time.Hour)))
	ts, ok, err := s.LastSample("p", 1)
	if err != nil || !ok || !ts.Equal(t0.Add(5*time.Minute)) {
		t.Fatalf("LastSample = %v %v %v", ts, ok, err)
	}
}

func srv(id int64, name string) hetzner.Server {
	return hetzner.Server{ID: id, Name: name, Cores: 2, Labels: map[string]string{"app": "myapp"}}
}

func TestMarkDeleted(t *testing.T) {
	s := open(t)
	if err := s.UpsertServers("p", []hetzner.Server{srv(1, "a"), srv(2, "b")}, day(0)); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkDeleted("p", []int64{2}, day(1)); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Servers("p", day(0), day(2))
	if err != nil || len(rows) != 2 {
		t.Fatalf("Servers = %+v, %v", rows, err)
	}
	for _, r := range rows {
		switch r.ID {
		case 1:
			if r.DeletedAt == nil || !r.DeletedAt.Equal(day(1)) {
				t.Errorf("server 1 DeletedAt = %v", r.DeletedAt)
			}
		case 2:
			if r.DeletedAt != nil {
				t.Errorf("server 2 DeletedAt = %v", r.DeletedAt)
			}
			if r.Cores != 2 || r.Labels["app"] != "myapp" {
				t.Errorf("server 2 = %+v", r)
			}
		}
	}
	// a second MarkDeleted does not move the deletion time
	s.MarkDeleted("p", []int64{2}, day(3))
	rows, _ = s.Servers("p", day(0), day(4))
	for _, r := range rows {
		if r.ID == 1 && !r.DeletedAt.Equal(day(1)) {
			t.Errorf("DeletedAt moved to %v", r.DeletedAt)
		}
	}
}

func TestServersAcrossRotation(t *testing.T) {
	s := open(t)
	s.UpsertServers("p", []hetzner.Server{srv(1, "a")}, day(1))
	s.UpsertServers("p", []hetzner.Server{srv(1, "a")}, day(3))
	s.UpsertServers("p", []hetzner.Server{srv(2, "a")}, day(3)) // new server, same name
	s.MarkDeleted("p", []int64{2}, day(3))
	s.UpsertServers("p", []hetzner.Server{srv(2, "a")}, day(5))

	rows, _ := s.Servers("p", day(1), day(5))
	if len(rows) != 2 {
		t.Fatalf("d1–d5: %d servers, want 2", len(rows))
	}
	rows, _ = s.Servers("p", day(4), day(5))
	if len(rows) != 1 || rows[0].ID != 2 {
		t.Fatalf("d4–d5: %+v, want only server 2", rows)
	}
	if !rows[0].FirstSeen.Equal(day(3)) || !rows[0].LastSeen.Equal(day(5)) {
		t.Fatalf("seen = %v..%v", rows[0].FirstSeen, rows[0].LastSeen)
	}
}

func TestSnapshots(t *testing.T) {
	s := open(t)
	s.InsertSnapshot("p", "storage_box", "backup", "storage.used_bytes", day(1), 10)
	s.InsertSnapshot("p", "storage_box", "backup", "storage.used_bytes", day(1), 10) // same key ignored
	s.InsertSnapshot("p", "storage_box", "backup", "storage.used_bytes", day(2), 20)
	s.InsertSnapshot("p", "traffic", "a", "traffic.ingoing_bytes", day(2), 5)
	got, err := s.Snapshots("p", "storage_box", day(0), day(3))
	if err != nil || len(got) != 2 || got[1].Value != 20 || got[0].Resource != "backup" {
		t.Fatalf("Snapshots = %+v, %v", got, err)
	}
}

func TestPrune(t *testing.T) {
	s := open(t)
	s.InsertSeries("p", 1, samples(day(0), day(5)))
	s.InsertSnapshot("p", "traffic", "a", "x", day(0), 1)
	n, err := s.Prune(day(1))
	if err != nil || n != 2 {
		t.Fatalf("Prune = %d, %v; want 2", n, err)
	}
	got, _ := s.Samples("p", 1, "cpu", day(0), day(6))
	if len(got) != 1 || !got[0].TS.Equal(day(5)) {
		t.Fatalf("after prune: %+v", got)
	}
}

func TestConcurrentOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "metrics.db")
	a, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	var wg sync.WaitGroup
	errs := make(chan error, 200)
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 100 {
			if _, err := a.InsertSeries("p", 1, samples(t0.Add(time.Duration(i)*time.Minute))); err != nil {
				errs <- err
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range 100 {
			if _, err := b.Samples("p", 1, "cpu", t0, t0.Add(time.Hour*3)); err != nil {
				errs <- err
			}
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent access: %v", err)
	}
}

func TestUpsertUsesCreatedAsFirstSeen(t *testing.T) {
	s := open(t)
	sv := srv(1, "a")
	sv.Created = day(-20)
	s.UpsertServers("p", []hetzner.Server{sv}, day(0))
	rows, _ := s.Servers("p", day(-30), day(1))
	if len(rows) != 1 || !rows[0].FirstSeen.Equal(day(-20)) || !rows[0].LastSeen.Equal(day(0)) {
		t.Fatalf("rows = %+v, want first seen = created", rows)
	}
}

func TestUpsertTracksLabelsSeenAndSpecs(t *testing.T) {
	s := open(t)
	sv := func(app string, cores int, typ string) []hetzner.Server {
		return []hetzner.Server{{ID: 1, Name: "web", Cores: cores, Type: typ, Labels: map[string]string{"app": app}, Created: day(1)}}
	}
	s.UpsertServers("p", sv("myapp-pending", 2, "cx22"), day(1).Add(time.Hour))
	s.UpsertServers("p", sv("myapp", 2, "cx22"), day(2))
	s.UpsertServers("p", sv("myapp-retired", 4, "cx32"), day(3))
	rows, err := s.Servers("p", day(0), day(4))
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	r := rows[0]
	if got := r.LabelsSeen["app"]; len(got) != 3 || got[0] != "myapp-pending" || got[2] != "myapp-retired" {
		t.Errorf("LabelsSeen = %v", r.LabelsSeen)
	}
	want := []Spec{{Since: day(1), Cores: 2, Type: "cx22"}, {Since: day(3), Cores: 4, Type: "cx32"}}
	if len(r.Specs) != 2 || r.Specs[0] != want[0] || r.Specs[1] != want[1] {
		t.Errorf("Specs = %+v, want %+v", r.Specs, want)
	}
	if r.CoresAt(day(2)) != 2 || r.CoresAt(day(3)) != 4 || r.CoresAt(day(0)) != 2 {
		t.Errorf("CoresAt wrong: %d %d %d", r.CoresAt(day(2)), r.CoresAt(day(3)), r.CoresAt(day(0)))
	}
}

func TestOpenMigratesVersion1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "metrics.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE servers (project TEXT NOT NULL, id INTEGER NOT NULL, name TEXT NOT NULL, labels TEXT NOT NULL DEFAULT '{}',
		  cores INTEGER NOT NULL DEFAULT 1, first_seen INTEGER NOT NULL, last_seen INTEGER NOT NULL, deleted_at INTEGER, PRIMARY KEY (project, id))`,
		fmt.Sprintf(`INSERT INTO servers VALUES ('p', 1, 'web', '{"app":"myapp"}', 2, %d, %d, NULL)`, day(1).Unix(), day(2).Unix()),
		`PRAGMA user_version = 1`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.Servers("p", day(0), day(3))
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	if rows[0].LabelsSeen["app"][0] != "myapp" || len(rows[0].Specs) != 1 || rows[0].Specs[0].Cores != 2 || !rows[0].Specs[0].Since.Equal(day(1)) {
		t.Fatalf("migrated row = %+v", rows[0])
	}
}

func TestUsage(t *testing.T) {
	s := open(t)
	s.UpsertServers("a", []hetzner.Server{{ID: 1, Name: "web", Cores: 1}}, day(1))
	s.InsertSeries("a", 1, samples(day(1), day(5), day(9)))
	s.InsertSeries("b", 2, samples(day(9)))
	s.InsertSnapshot("a", "traffic", "web", "traffic.outgoing_bytes", day(9), 1)
	u, err := s.Usage(day(4))
	if err != nil {
		t.Fatal(err)
	}
	if len(u) != 2 {
		t.Fatalf("usage = %+v, want projects a and b", u)
	}
	a := u[0]
	if a.Project != "a" || a.Servers != 1 || a.Samples != 3 || a.RecentSamples != 2 || a.Snapshots != 1 ||
		!a.Oldest.Equal(day(1)) || !a.Newest.Equal(day(9)) {
		t.Fatalf("a = %+v", a)
	}
	if u[1].Project != "b" || u[1].Samples != 1 {
		t.Fatalf("b = %+v", u[1])
	}
}

// bytesPerSample stores one day of one server (9 series, one sample a
// minute, realistic values) and returns the database pages used per sample.
func bytesPerSample(t *testing.T, s *Store) float64 {
	t.Helper()
	names := []string{"cpu", "disk.0.iops.read", "disk.0.iops.write", "disk.0.bandwidth.read", "disk.0.bandwidth.write",
		"network.0.pps.in", "network.0.pps.out", "network.0.bandwidth.in", "network.0.bandwidth.out"}
	series := hetzner.Series{}
	n := 0
	for i, name := range names {
		for m := range 1440 {
			series[name] = append(series[name], hetzner.Sample{TS: t0.Add(time.Duration(m) * time.Minute), Value: float64(m*7+i) / 3})
			n++
		}
	}
	if _, err := s.InsertSeries("myapp-production", 181553850, series); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	var pages, size int64
	if err := s.db.QueryRow(`PRAGMA page_count`).Scan(&pages); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`PRAGMA page_size`).Scan(&size); err != nil {
		t.Fatal(err)
	}
	return float64(pages*size) / float64(n)
}

func TestSamplesAreCompact(t *testing.T) {
	// project and series names once per series, not once per sample
	b := bytesPerSample(t, open(t))
	t.Logf("%.1f bytes per sample", b)
	if b > 35 {
		t.Fatalf("%.0f bytes per sample, want at most 35", b)
	}
}

func TestOpenMigratesVersion2Samples(t *testing.T) {
	path := filepath.Join(t.TempDir(), "metrics.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE samples (project TEXT NOT NULL, server_id INTEGER NOT NULL, series TEXT NOT NULL, ts INTEGER NOT NULL,
		  value REAL NOT NULL, PRIMARY KEY (project, server_id, series, ts)) WITHOUT ROWID`,
		`CREATE INDEX samples_ts ON samples (ts)`,
		fmt.Sprintf(`INSERT INTO samples VALUES ('p', 1, 'cpu', %d, 10), ('p', 1, 'cpu', %d, 20), ('p', 1, 'disk.0.iops.read', %d, 3), ('q', 2, 'cpu', %d, 4)`,
			day(1).Unix(), day(2).Unix(), day(1).Unix(), day(3).Unix()),
		`PRAGMA user_version = 2`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.Samples("p", 1, "cpu", day(0), day(5))
	if err != nil || len(got) != 2 || got[0].Value != 10 || !got[1].TS.Equal(day(2)) {
		t.Fatalf("cpu after migration = %+v, %v", got, err)
	}
	if last, ok, _ := s.LastSample("q", 2); !ok || !last.Equal(day(3)) {
		t.Fatalf("LastSample(q, 2) = %v, %v", last, ok)
	}
	var old int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name IN ('samples', 'samples_ts')`).Scan(&old); err != nil || old != 0 {
		t.Fatalf("old table and index left: %d, %v", old, err)
	}
	// the space VACUUM freed is not parked in the write-ahead log
	if fi, err := os.Stat(path + "-wal"); err == nil && fi.Size() > 0 {
		t.Fatalf("write-ahead log holds %d bytes after the migration", fi.Size())
	}
	// opening again is a no-op
	s.Close()
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Samples("p", 1, "disk.0.iops.read", day(0), day(5)); len(got) != 1 {
		t.Fatalf("reopen lost samples: %+v", got)
	}
}

func TestConcurrentOpenMigratesOnce(t *testing.T) {
	for range 3 {
		path := filepath.Join(t.TempDir(), "metrics.db")
		db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)")
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{
			`CREATE TABLE samples (project TEXT NOT NULL, server_id INTEGER NOT NULL, series TEXT NOT NULL, ts INTEGER NOT NULL,
			  value REAL NOT NULL, PRIMARY KEY (project, server_id, series, ts)) WITHOUT ROWID`,
			// enough rows that the migration takes long enough to overlap
			fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < 20000)
			  INSERT INTO samples SELECT 'p', 1, 'cpu', %d + i * 60, i FROM n`, day(1).Unix()),
			`PRAGMA user_version = 2`,
		} {
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		db.Close()
		var wg sync.WaitGroup
		errs := make(chan error, 2)
		for range 2 { // a scheduled sync and an interactive command
			wg.Go(func() {
				s, err := Open(path)
				if err == nil {
					s.Close()
				}
				errs <- err
			})
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("concurrent open of a version 2 database: %v", err)
			}
		}
	}
}
