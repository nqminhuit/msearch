#!/usr/bin/env bash
# Builds the search index from the crawl state and uploads it to the rolling release.
set -euo pipefail

: "${STATE_DIR:?}" "${GH_TOKEN:?}" "${GH_REPO:?}" "${COMMIT_SHA:?}" "${RUN_URL:?}"
TAG=index-latest
# hymnindex never overwrites, so always build into a fresh directory.
out="$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/index.XXXXXX")"

line=$(./bin/hymnindex -state "$STATE_DIR/state.sqlite" -out "$out/search.sqlite" | grep '^documents=' | tail -n 1 || true)
echo "$line"
documents=$(sed -n 's/.*documents=\([0-9]*\).*/\1/p' <<<"$line")
content_id=$(sed -n 's/.*content_id=\([^ ]*\).*/\1/p' <<<"$line")
sha=$(sed -n 's/.*sha256=\([^ ]*\).*/\1/p' <<<"$line")

if [ -z "$documents" ] || [ "$documents" -eq 0 ] || [ -z "$content_id" ]; then
  echo "::error::refusing to publish an index with no documents"
  exit 1
fi

(cd "$out" && sha256sum search.sqlite >search.sqlite.sha256)

notes="built=$(date -u +%Y-%m-%dT%H:%M:%SZ)
commit=$COMMIT_SHA
run=$RUN_URL
documents=$documents
content_id=$content_id
sha256=$sha
hymnserve must come from a build with the same snapshot schema (this commit or a later master without schema changes)."

assets=("$out/search.sqlite" "$out/search.sqlite.sha256")
if ! gh release view "$TAG" >/dev/null 2>&1; then
  gh release create "$TAG" "${assets[@]}" --target master --title "msearch index (latest)" --notes "$notes"
elif gh release view "$TAG" --json body -q .body | tr -d '\r' | grep -Fxq "content_id=$content_id"; then
  echo "index unchanged; not uploading"
else
  gh release upload "$TAG" "${assets[@]}" --clobber
  gh release edit "$TAG" --notes "$notes"
fi
