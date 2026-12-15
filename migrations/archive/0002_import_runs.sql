CREATE TABLE import_runs (
  id INTEGER PRIMARY KEY,
  source_id TEXT NOT NULL,
  collection TEXT NOT NULL CHECK (collection IN ('docs','qa','articles','notes')),
  started_at TEXT NOT NULL,
  finished_at TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('completed','stopped','interrupted','failed')),
  fetched INTEGER NOT NULL CHECK (fetched >= 0),
  archived INTEGER NOT NULL CHECK (archived >= 0),
  unchanged INTEGER NOT NULL CHECK (unchanged >= 0),
  partial INTEGER NOT NULL CHECK (partial >= 0),
  skipped INTEGER NOT NULL CHECK (skipped >= 0),
  failed INTEGER NOT NULL CHECK (failed >= 0),
  bytes_stored INTEGER NOT NULL CHECK (bytes_stored >= 0),
  issues_dropped INTEGER NOT NULL CHECK (issues_dropped >= 0),
  error TEXT NOT NULL DEFAULT ''
);
CREATE INDEX import_runs_source ON import_runs(source_id, id);
CREATE TABLE import_issues (
  run_id INTEGER NOT NULL REFERENCES import_runs(id) ON DELETE CASCADE,
  seq INTEGER NOT NULL,
  path TEXT NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('failed','skipped','warning')),
  reason TEXT NOT NULL,
  PRIMARY KEY (run_id, seq)
);
