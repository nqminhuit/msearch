-- SQLite cannot alter a CHECK; rebuild sources. Deferred FKs let urls keep
-- referencing sources while it is dropped and refilled in this transaction.
PRAGMA defer_foreign_keys = ON;
CREATE TEMP TABLE sources_0004 AS SELECT id, origin, enabled, config_hash, next_allowed_at, paused_until, last_success_at, lyric_mode FROM sources;
DROP TABLE sources;
CREATE TABLE sources (
    id TEXT PRIMARY KEY NOT NULL,
    origin TEXT NOT NULL,
    enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    config_hash TEXT NOT NULL,
    next_allowed_at INTEGER NOT NULL DEFAULT 0,
    paused_until INTEGER NOT NULL DEFAULT 0,
    last_success_at INTEGER,
    lyric_mode TEXT NOT NULL DEFAULT 'synthetic'
        CHECK (lyric_mode IN ('synthetic', 'metadata-only', 'text'))
);
INSERT INTO sources (id, origin, enabled, config_hash, next_allowed_at, paused_until, last_success_at, lyric_mode)
    SELECT id, origin, enabled, config_hash, next_allowed_at, paused_until, last_success_at, lyric_mode FROM sources_0004;
DROP TABLE sources_0004;

-- DROP TABLE removed 0002's triggers; recreate them unchanged.
CREATE TRIGGER sources_lyric_mode_immutable
BEFORE UPDATE OF lyric_mode ON sources
WHEN NEW.lyric_mode IS NOT OLD.lyric_mode
BEGIN
    SELECT RAISE(ABORT, 'source lyric_mode is immutable; use a new state database and snapshot');
END;

CREATE TRIGGER sources_lyric_mode_no_replace
BEFORE INSERT ON sources
WHEN EXISTS (SELECT 1 FROM sources WHERE id = NEW.id AND lyric_mode IS NOT NEW.lyric_mode)
BEGIN
    SELECT RAISE(ABORT, 'source lyric_mode is immutable; use a new state database and snapshot');
END;
