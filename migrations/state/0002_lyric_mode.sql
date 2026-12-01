-- Version 1 supported only synthetic lyrics. Do not relabel its rows as
-- metadata-only; those databases may still contain the original content.
ALTER TABLE sources ADD COLUMN lyric_mode TEXT NOT NULL DEFAULT 'synthetic'
    CHECK (lyric_mode IN ('synthetic', 'metadata-only'));

-- Refuse in-place changes even for disabled sources or inactive hymns. A new
-- corpus must be imported into new state and built as a new snapshot.
CREATE TRIGGER sources_lyric_mode_immutable
BEFORE UPDATE OF lyric_mode ON sources
WHEN NEW.lyric_mode IS NOT OLD.lyric_mode
BEGIN
    SELECT RAISE(ABORT, 'source lyric_mode is immutable; use a new state database and snapshot');
END;

-- Also reject INSERT OR REPLACE on an existing ID with a different mode.
CREATE TRIGGER sources_lyric_mode_no_replace
BEFORE INSERT ON sources
WHEN EXISTS (SELECT 1 FROM sources WHERE id = NEW.id AND lyric_mode IS NOT NEW.lyric_mode)
BEGIN
    SELECT RAISE(ABORT, 'source lyric_mode is immutable; use a new state database and snapshot');
END;
