#!/bin/sh
set -eu
if [ "$#" -lt 1 ]; then echo "usage: mem-search.sh QUERY" >&2; exit 2; fi
: "${MEMDOCK_URL:?set MEMDOCK_URL}"
. "$(dirname "$0")/mem-read-scope.sh"
payload=$(jq -nc --arg query "$1" --arg tag "${MEMDOCK_TAG:-}" --arg category "${MEMDOCK_CATEGORY:-}" \
  --arg project_id "$project_id" --arg project_name "${MEMDOCK_PROJECT_NAME:-}" --arg repository "$remote" \
  --arg knowledge_base_id "${MEMDOCK_KNOWLEDGE_BASE_ID:-}" --arg knowledge_base_name "${MEMDOCK_KNOWLEDGE_BASE_NAME:-}" \
  --arg scope "${MEMDOCK_SCOPE:-}" --arg sort "${MEMDOCK_SORT:-relevance}" --arg only "${MEMDOCK_PROJECT_ONLY:-false}" \
  '{project_id:$project_id,project_name:$project_name,repository:$repository,knowledge_base_id:$knowledge_base_id,
    knowledge_base_name:$knowledge_base_name,scope:$scope,query:$query,limit:5,tag:$tag,category:$category,
    sort:$sort,project_only:($only=="true")} | with_entries(select(.value!=""))')
printf '%s' "$payload" | curl --fail-with-body -sS -H "X-MemDock-Write-Secret: ${MEMDOCK_WRITE_SECRET:-}" -H 'Content-Type: application/json' -d @- "$MEMDOCK_URL/api/v1/memories/search"
