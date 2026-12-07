-- Rejected redirects were parked for 30 days (deniedRevisit); failure backoff is capped at 7 days, so only those exceed 8 days.
-- Make them due now; genuinely robots-denied URLs are just re-checked against robots without a content request.
UPDATE urls SET next_fetch_at = CAST(strftime('%s','now') AS INTEGER)
WHERE last_fetch_kind = 'failure' AND http_status IS NULL AND status IN ('pending','active','missing')
  AND next_fetch_at > CAST(strftime('%s','now') AS INTEGER) + 8*24*3600;
