#!/bin/sh
# A user-selected scope is independent of the current checkout.
project_id=${MEMDOCK_PROJECT_ID:-}
remote=""
if [ -z "${MEMDOCK_PROJECT_NAME:-}${MEMDOCK_KNOWLEDGE_BASE_ID:-}${MEMDOCK_KNOWLEDGE_BASE_NAME:-}${MEMDOCK_SCOPE:-}" ]; then
  . "$(dirname "$0")/mem-project.sh"
  if [ -z "$remote" ] && [ -z "$project_id" ]; then
    echo "No binding. Ask for a project or library name. Use MEMDOCK_SCOPE=shared only for explicitly requested public knowledge." >&2
    exit 1
  fi
fi
