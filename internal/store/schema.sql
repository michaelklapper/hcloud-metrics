CREATE TABLE IF NOT EXISTS servers (
    project    TEXT    NOT NULL,
    id         INTEGER NOT NULL,
    name       TEXT    NOT NULL,
    labels     TEXT    NOT NULL DEFAULT '{}',
    labels_seen TEXT   NOT NULL DEFAULT '{}', -- key → every value seen, for selectors across rotations
    cores      INTEGER NOT NULL DEFAULT 1,
    first_seen INTEGER NOT NULL,
    last_seen  INTEGER NOT NULL,
    deleted_at INTEGER,
    PRIMARY KEY (project, id)
);

-- one row per metric series of a server; points refer to it by id, so the
-- names are stored once per series instead of once per sample
CREATE TABLE IF NOT EXISTS series (
    id        INTEGER PRIMARY KEY,
    project   TEXT    NOT NULL,
    server_id INTEGER NOT NULL,
    name      TEXT    NOT NULL,
    UNIQUE (project, server_id, name)
);

CREATE TABLE IF NOT EXISTS points (
    series_id INTEGER NOT NULL,
    ts        INTEGER NOT NULL,
    value     REAL    NOT NULL,
    PRIMARY KEY (series_id, ts)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS snapshots (
    project  TEXT    NOT NULL,
    kind     TEXT    NOT NULL,
    resource TEXT    NOT NULL,
    metric   TEXT    NOT NULL,
    ts       INTEGER NOT NULL,
    value    REAL    NOT NULL,
    PRIMARY KEY (project, kind, resource, metric, ts)
) WITHOUT ROWID;

-- server type history: one row per change, so CPU is normalized by the
-- vCPU count a server had at the time (resizes)
CREATE TABLE IF NOT EXISTS server_specs (
    project     TEXT    NOT NULL,
    server_id   INTEGER NOT NULL,
    since       INTEGER NOT NULL,
    cores       INTEGER NOT NULL,
    server_type TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (project, server_id, since)
) WITHOUT ROWID;
