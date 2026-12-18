CREATE TABLE IF NOT EXISTS servers (
    project    TEXT    NOT NULL,
    id         INTEGER NOT NULL,
    name       TEXT    NOT NULL,
    labels     TEXT    NOT NULL DEFAULT '{}',
    cores      INTEGER NOT NULL DEFAULT 1,
    first_seen INTEGER NOT NULL,
    last_seen  INTEGER NOT NULL,
    deleted_at INTEGER,
    PRIMARY KEY (project, id)
);

CREATE TABLE IF NOT EXISTS samples (
    project   TEXT    NOT NULL,
    server_id INTEGER NOT NULL,
    series    TEXT    NOT NULL,
    ts        INTEGER NOT NULL,
    value     REAL    NOT NULL,
    PRIMARY KEY (project, server_id, series, ts)
) WITHOUT ROWID;

CREATE INDEX IF NOT EXISTS samples_ts ON samples (ts);

CREATE TABLE IF NOT EXISTS snapshots (
    project  TEXT    NOT NULL,
    kind     TEXT    NOT NULL,
    resource TEXT    NOT NULL,
    metric   TEXT    NOT NULL,
    ts       INTEGER NOT NULL,
    value    REAL    NOT NULL,
    PRIMARY KEY (project, kind, resource, metric, ts)
) WITHOUT ROWID;

PRAGMA user_version = 1;
