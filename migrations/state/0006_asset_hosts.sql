-- Extra HTTPS origins a source's asset links may use, as a JSON array.
ALTER TABLE sources ADD COLUMN asset_hosts_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(asset_hosts_json));
