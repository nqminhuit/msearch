-- Request accounting is keyed by the actual destination hostname, not by
-- source ID or HTTP origin. The source timing columns predate admission and
-- are not used by it. Host spacing/pause use UTC Unix milliseconds; other
-- timestamps (including the UTC midnight accounting key) remain Unix seconds.
ALTER TABLE urls ADD COLUMN last_fetch_kind TEXT CHECK (last_fetch_kind IN (
    'success', 'not-modified', 'failure', 'parser-failure', 'missing'
));

CREATE TABLE request_hosts (
    hostname TEXT PRIMARY KEY NOT NULL,
    next_allowed_ms INTEGER,
    paused_until_ms INTEGER
) WITHOUT ROWID;

CREATE TABLE run_host_requests (
    run_id TEXT NOT NULL REFERENCES crawl_runs(id) ON DELETE CASCADE,
    hostname TEXT NOT NULL,
    request_count INTEGER NOT NULL CHECK (request_count > 0),
    PRIMARY KEY (run_id, hostname)
) WITHOUT ROWID;

CREATE TABLE day_host_requests (
    utc_day INTEGER NOT NULL,
    hostname TEXT NOT NULL,
    request_count INTEGER NOT NULL CHECK (request_count > 0),
    PRIMARY KEY (utc_day, hostname)
) WITHOUT ROWID;
