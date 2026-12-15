ALTER TABLE import_runs ADD COLUMN assets_stored INTEGER NOT NULL DEFAULT 0 CHECK (assets_stored >= 0);
ALTER TABLE import_runs ADD COLUMN assets_reused INTEGER NOT NULL DEFAULT 0 CHECK (assets_reused >= 0);
ALTER TABLE import_runs ADD COLUMN asset_bytes_stored INTEGER NOT NULL DEFAULT 0 CHECK (asset_bytes_stored >= 0);
ALTER TABLE import_runs ADD COLUMN assets_failed INTEGER NOT NULL DEFAULT 0 CHECK (assets_failed >= 0);
