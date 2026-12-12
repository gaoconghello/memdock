#!/bin/sh
set -eu
if [ "$#" -lt 1 ]; then echo "usage: mem-search.sh QUERY" >&2; exit 2; fi
: "${MEMDOCK_URL:?set MEMDOCK_URL}"
. "$(dirname "$0")/mem-project.sh"
select_existing_project
kb=${MEMDOCK_KNOWLEDGE_BASE_ID:-}
payload=$(jq -nc --arg project_id "$project_id" --arg knowledge_base_id "$kb" --arg query "$1" --arg tag "${MEMDOCK_TAG:-}" --arg category "${MEMDOCK_CATEGORY:-}" --arg sort "${MEMDOCK_SORT:-relevance}" --arg only "${MEMDOCK_PROJECT_ONLY:-false}" '{project_id:$project_id,query:$query,limit:5,tag:$tag,category:$category,sort:$sort,project_only:($only=="true")} + (if $knowledge_base_id=="" then {} else {knowledge_base_id:$knowledge_base_id} end)')
printf '%s' "$payload" | curl -fsS -H "X-MemDock-Write-Secret: ${MEMDOCK_WRITE_SECRET:-}" -H 'Content-Type: application/json' -d @- "$MEMDOCK_URL/api/v1/memories/search"
