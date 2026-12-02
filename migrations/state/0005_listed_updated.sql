-- Feed/sitemap hints for hymn URLs, UTC Unix seconds. listed_updated_at is the
-- newest `updated`/`lastmod` any feed or sitemap gave; listed_seen_at is when a
-- discovery fetch last reported it.
ALTER TABLE urls ADD COLUMN listed_updated_at INTEGER;
ALTER TABLE urls ADD COLUMN listed_seen_at INTEGER;
