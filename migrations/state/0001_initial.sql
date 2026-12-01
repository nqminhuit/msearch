CREATE TABLE sources (
    id TEXT PRIMARY KEY NOT NULL,
    origin TEXT NOT NULL,
    enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    config_hash TEXT NOT NULL,
    next_allowed_at INTEGER NOT NULL DEFAULT 0,
    paused_until INTEGER NOT NULL DEFAULT 0,
    last_success_at INTEGER
);

CREATE TABLE urls (
    id INTEGER PRIMARY KEY,
    source_id TEXT NOT NULL REFERENCES sources(id),
    url TEXT NOT NULL UNIQUE,
    kind TEXT NOT NULL CHECK (kind IN ('sitemap', 'feed', 'listing', 'hymn')),
    discovered_at INTEGER NOT NULL,
    last_fetch_at INTEGER,
    last_success_at INTEGER,
    next_fetch_at INTEGER NOT NULL,
    etag TEXT,
    last_modified TEXT,
    content_hash TEXT,
    http_status INTEGER,
    failure_count INTEGER NOT NULL DEFAULT 0 CHECK (failure_count >= 0),
    missing_count INTEGER NOT NULL DEFAULT 0 CHECK (missing_count >= 0),
    status TEXT NOT NULL CHECK (status IN ('pending', 'active', 'missing', 'blocked', 'disabled'))
);

CREATE INDEX urls_next_fetch_at_id ON urls (next_fetch_at, id);
CREATE INDEX urls_source_id_next_fetch_at ON urls (source_id, next_fetch_at);

CREATE TABLE hymns (
    id INTEGER PRIMARY KEY,
    url_id INTEGER NOT NULL UNIQUE REFERENCES urls(id),
    title TEXT NOT NULL CHECK (length(trim(title)) > 0),
    alternate_titles TEXT NOT NULL DEFAULT '',
    composer TEXT NOT NULL DEFAULT '',
    lyricist TEXT NOT NULL DEFAULT '',
    opening_line TEXT NOT NULL DEFAULT '',
    lyrics TEXT NOT NULL DEFAULT '',
    categories_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(categories_json) AND json_type(categories_json) = 'array'),
    assets_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(assets_json) AND json_type(assets_json) = 'array'),
    language TEXT NOT NULL DEFAULT 'vi',
    content_hash TEXT NOT NULL,
    parser_version TEXT NOT NULL,
    extracted_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

-- No fetch or retry logic runs as part of opening this database. Times throughout
-- the schema are UTC Unix seconds; a retry time of 0 means no scheduled delay.
CREATE TABLE robots_cache (
    origin TEXT NOT NULL,
    user_agent TEXT NOT NULL,
    fetched_at INTEGER,
    expires_at INTEGER,
    http_status INTEGER,
    etag TEXT,
    last_modified TEXT,
    body BLOB CHECK (length(CAST(body AS BLOB)) <= 524288),
    failure_count INTEGER NOT NULL DEFAULT 0 CHECK (failure_count >= 0),
    next_retry_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (origin, user_agent)
);

CREATE TABLE crawl_runs (
    id TEXT PRIMARY KEY NOT NULL,
    started_at INTEGER NOT NULL,
    finished_at INTEGER,
    code_version TEXT NOT NULL,
    config_hash TEXT NOT NULL,
    request_count INTEGER NOT NULL DEFAULT 0 CHECK (request_count >= 0),
    response_1xx INTEGER NOT NULL DEFAULT 0 CHECK (response_1xx >= 0),
    response_2xx INTEGER NOT NULL DEFAULT 0 CHECK (response_2xx >= 0),
    response_3xx INTEGER NOT NULL DEFAULT 0 CHECK (response_3xx >= 0),
    response_4xx INTEGER NOT NULL DEFAULT 0 CHECK (response_4xx >= 0),
    response_5xx INTEGER NOT NULL DEFAULT 0 CHECK (response_5xx >= 0),
    changed_pages INTEGER NOT NULL DEFAULT 0 CHECK (changed_pages >= 0),
    extraction_failures INTEGER NOT NULL DEFAULT 0 CHECK (extraction_failures >= 0),
    outcome TEXT NOT NULL DEFAULT 'running'
);

CREATE INDEX crawl_runs_started_at ON crawl_runs (started_at);
