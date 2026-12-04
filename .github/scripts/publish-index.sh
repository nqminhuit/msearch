#!/usr/bin/env bash
# Builds the search index from the crawl state and uploads it to the rolling release.
set -euo pipefail

: "${STATE_DIR:?}" "${GH_TOKEN:?}" "${GH_REPO:?}" "${COMMIT_SHA:?}" "${RUN_URL:?}" "${INDEX_KIND:?}"
TAG=index-latest
case "$INDEX_KIND" in
  partial | complete) ;;
  *)
    echo "::error::INDEX_KIND must be partial or complete, got '$INDEX_KIND'"
    exit 1
    ;;
esac
# hymnindex never overwrites, so always build into a fresh directory.
out="$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/index.XXXXXX")"

status=0
output=$(./bin/hymnindex -state "$STATE_DIR/state.sqlite" -out "$out/search.sqlite" 2>&1) || status=$?
printf '%s\n' "$output"
if [ "$status" -ne 0 ]; then
  # An empty state is expected early in a first crawl; any other failure is real.
  if [ "$INDEX_KIND" = partial ] && grep -Fq 'no active hymns' <<<"$output"; then
    echo "::notice::no documents yet; not publishing a partial index"
    exit 0
  fi
  echo "::error::hymnindex failed (exit $status)"
  exit 1
fi
line=$(grep '^documents=' <<<"$output" | tail -n 1 || true)
documents=$(sed -n 's/.*documents=\([0-9]*\).*/\1/p' <<<"$line")
content_id=$(sed -n 's/.*content_id=\([^ ]*\).*/\1/p' <<<"$line")
sha=$(sed -n 's/.*sha256=\([^ ]*\).*/\1/p' <<<"$line")

if [ -z "$documents" ] || [ "$documents" -eq 0 ] || [ -z "$content_id" ] || [ -z "$sha" ]; then
  echo "::error::hymnindex succeeded but reported no usable documents line"
  exit 1
fi

(cd "$out" && sha256sum search.sqlite >search.sqlite.sha256)

if [ "$INDEX_KIND" = partial ]; then
  summary="Partial index: $documents pages. The crawl pass had not finished; later runs replace it."
else
  summary="Complete index: $documents pages."
fi
notes="$summary
index=$INDEX_KIND
pages=$documents
built=$(date -u +%Y-%m-%dT%H:%M:%SZ)
commit=$COMMIT_SHA
run=$RUN_URL
content_id=$content_id
sha256=$sha
hymnserve must come from a build with the same snapshot schema (this commit or a later master without schema changes)."

assets=("$out/search.sqlite" "$out/search.sqlite.sha256")
if ! body=$(gh release view "$TAG" --json body -q .body 2>/dev/null); then
  gh release create "$TAG" "${assets[@]}" --target master --title "msearch index (latest)" --notes "$notes"
  exit 0
fi
body=$(tr -d '\r' <<<"$body")
if grep -Fxq "content_id=$content_id" <<<"$body"; then
  if grep -Fxq "index=$INDEX_KIND" <<<"$body"; then
    echo "index unchanged; not uploading"
  else
    gh release edit "$TAG" --notes "$notes"
    echo "index content unchanged; only the release notes were updated"
  fi
else
  gh release upload "$TAG" "${assets[@]}" --clobber
  gh release edit "$TAG" --notes "$notes"
fi
