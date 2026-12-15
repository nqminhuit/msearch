CREATE TABLE documents (
  id TEXT PRIMARY KEY,
  collection TEXT NOT NULL CHECK (collection IN ('docs','qa','articles','notes')),
  source_id TEXT NOT NULL,
  archive_path TEXT NOT NULL UNIQUE,
  content_hash TEXT NOT NULL,
  content_bytes INTEGER NOT NULL CHECK (content_bytes >= 0),
  status TEXT NOT NULL CHECK (status IN ('complete','partial')),
  fetched_at TEXT NOT NULL,
  recorded_at TEXT NOT NULL
);
CREATE INDEX documents_source ON documents(collection, source_id);
