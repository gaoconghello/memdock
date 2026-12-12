#!/bin/sh
set -eu
: "${MEMDOCK_URL:?set MEMDOCK_URL}"
. "$(dirname "$0")/mem-read-scope.sh"
curl --fail-with-body -sSG -H "X-MemDock-Write-Secret: ${MEMDOCK_WRITE_SECRET:-}" \
  --data-urlencode "scope=${MEMDOCK_SCOPE:-}" \
  --data-urlencode "project_name=${MEMDOCK_PROJECT_NAME:-}" \
  --data-urlencode "repository=$remote" \
  --data-urlencode "knowledge_base_name=${MEMDOCK_KNOWLEDGE_BASE_NAME:-}" \
  --data-urlencode "project_id=$project_id" \
  --data-urlencode "project_only=${MEMDOCK_PROJECT_ONLY:-false}" \
  --data-urlencode "knowledge_base_id=${MEMDOCK_KNOWLEDGE_BASE_ID:-}" \
  --data-urlencode "category=${MEMDOCK_CATEGORY:-}" \
  --data-urlencode "tag=${MEMDOCK_TAG:-}" "$MEMDOCK_URL/api/v1/memories"
