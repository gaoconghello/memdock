#!/bin/sh
# A user-selected scope is independent of the current checkout.
project_id=${MEMDOCK_PROJECT_ID:-}
remote=""
read_project_name=${MEMDOCK_PROJECT_NAME:-}
if [ -z "${MEMDOCK_PROJECT_NAME:-}${MEMDOCK_KNOWLEDGE_BASE_ID:-}${MEMDOCK_KNOWLEDGE_BASE_NAME:-}${MEMDOCK_SCOPE:-}" ]; then
  memdock_read_only=true
  . "$(dirname "$0")/mem-project.sh"
  if [ -z "$remote" ] && [ -z "$project_id" ]; then
    if [ -n "$repo" ]; then
      echo "Git checkout has no remote or binding. Ask the user to select a project." >&2
      exit 1
    fi
    # Only non-Git reads may resolve the physical folder's basename. The
    # server rejects unknown and ambiguous names without widening the scope.
    read_project_name=$(basename "$binding_path")
    case "$read_project_name" in ""|/|[A-Za-z]:) echo "No folder name. Select a project." >&2; exit 1;; esac
  fi
fi
