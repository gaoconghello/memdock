#!/bin/sh
set -eu

if [ "$#" -lt 2 ] || [ "$#" -gt 3 ]; then echo "usage: mem-save.sh TITLE CONTENT [TAGS_CSV]" >&2; exit 2; fi
: "${MEMDOCK_URL:?set MEMDOCK_URL}"
secure_mode=false
if [ "${MEMDOCK_MODE:-}" = secure ]; then secure_mode=true; fi
if [ ! -t 0 ]; then echo "mem-save requires an interactive terminal for explicit user confirmation" >&2; exit 1; fi

title=$1
content=$2
summary=${MEMDOCK_SUMMARY:-}
tags_json=$(jq -cn --arg tags "${3:-}" 'if $tags=="" then [] else $tags|split(",") end')
confirm_save() {
  printf 'Title: %s\nSummary: %s\nContent:\n%s\nTags: %s\n' "$title" "${summary:-(none)}" "$content" "$tags_json" >&2
  printf 'Save this memory? Type y to confirm: ' >&2
  IFS= read -r answer
  [ "$answer" = y ] || { echo "cancelled" >&2; exit 1; }
  [ -n "${MEMDOCK_WRITE_SECRET:-}" ] && [ "${#MEMDOCK_WRITE_SECRET}" -ge 32 ] || { echo "set MEMDOCK_WRITE_SECRET (at least 32 bytes)" >&2; exit 1; }
}

save_memory() {
  payload=$(jq -nc --arg key "$1" --arg value "$2" --arg title "$title" --arg content "$content" --arg summary "$summary" --argjson tags "$tags_json" \
    '{($key):$value,title:$title,content:$content,tags:$tags} + (if $summary=="" then {} else {summary:$summary} end)')
  printf '%s' "$payload" | curl --fail-with-body -sS -H "X-MemDock-Write-Secret: $MEMDOCK_WRITE_SECRET" -H 'Content-Type: application/json' -d @- "$MEMDOCK_URL/api/v1/memories"
}

# A shared save never inspects the checkout or changes local project bindings.
scope=${MEMDOCK_SCOPE:-}
kb=${MEMDOCK_KNOWLEDGE_BASE_ID:-}
if [ -n "$scope" ] || [ -n "$kb" ]; then
  if [ -n "$scope" ]; then
    [ "$scope" = shared ] && [ -z "$kb" ] || { echo "use MEMDOCK_SCOPE=shared or MEMDOCK_KNOWLEDGE_BASE_ID, not both" >&2; exit 1; }
    printf 'Memory target: sole shared library\n' >&2
    confirm_save
    save_memory scope shared
  else
    printf 'Shared library ID: %s\n' "$kb" >&2
    confirm_save
    save_memory knowledge_base_id "$kb"
  fi
  exit 0
fi

memdock_read_only=false
. "$(dirname "$0")/mem-project.sh"
if [ "$secure_mode" != true ] && [ -z "$remote" ] && [ -z "$project_id" ]; then
  matches=$(curl -fsS -H "X-MemDock-Write-Secret: ${MEMDOCK_WRITE_SECRET:-}" "$MEMDOCK_URL/api/v1/projects" | jq -c --arg name "$project_name" '[.projects[] | select(.name==$name or ((.aliases // []) | index($name)!=null))]')
  count=$(printf '%s' "$matches" | jq 'length')
  if [ "$count" -gt 0 ]; then
    printf '%s\n' '已有同名项目：' >&2
    printf '%s' "$matches" | jq -r 'to_entries[] | "  \(.key+1)) \(.value.id)"' >&2
    printf '输入编号选择，或输入 n 创建新项目：' >&2
    IFS= read -r choice
    if [ "$choice" != n ]; then
      case "$choice" in ''|*[!0-9]*) echo "invalid project selection" >&2; exit 1;; esac
      [ "$choice" -ge 1 ] && [ "$choice" -le "$count" ] || { echo "invalid project selection" >&2; exit 1; }
      project_id=$(printf '%s' "$matches" | jq -r ".[$((choice-1))].id")
    fi
  fi
fi
# Resolve an existing target without changing server state before confirmation.
if [ "$secure_mode" = true ]; then
  [ -n "${MEMDOCK_WRITE_SECRET:-}" ] || { echo "set MEMDOCK_WRITE_SECRET for Secure project lookup" >&2; exit 1; }
fi
project=""
if [ -n "$project_id" ] || [ -n "$remote" ]; then
  lookup_payload=$(jq -nc --arg repository "$remote" --arg project_id "$project_id" '{repository:$repository} + (if $project_id=="" then {} else {project_id:$project_id} end)')
  # A selected ID must exist; never replace a failed selection with a new project.
  if [ -n "$project_id" ] || [ "$secure_mode" = true ]; then
    project=$(lookup_project) || exit 1
  else
    # A new Git remote can be initialized after the user confirms the target.
    lookup_file=$(mktemp)
    trap 'rm -f "$lookup_file"' EXIT HUP INT TERM
    status=$(printf '%s' "$lookup_payload" | curl -sS -o "$lookup_file" -w '%{http_code}' -H 'Content-Type: application/json' -d @- "$MEMDOCK_URL/api/v1/projects/lookup") || exit 1
    case "$status" in
      200) project=$(cat "$lookup_file") ;;
      404) ;;
      *) cat "$lookup_file" >&2; echo "project lookup failed ($status)" >&2; exit 1 ;;
    esac
    rm -f "$lookup_file"
    trap - EXIT HUP INT TERM
  fi
fi
if [ "$secure_mode" = true ] && [ -z "$project" ]; then
  echo "no project binding; select an authorized project before saving" >&2; exit 1
fi
if [ -n "$project" ]; then
  project_id=$(printf '%s' "$project" | jq -er '.project_id')
  target_name=$(printf '%s' "$project" | jq -er '.name')
  target_id=$project_id
else
  target_name=$project_name
  target_id='(new project)'
fi
printf 'Directory: %s\nTarget project: %s\nProject ID: %s\n' "$binding_path" "$target_name" "$target_id" >&2
confirm_save
# An existing target has already been verified. Saving must not bind a repository.
if [ -z "$project_id" ]; then
  resolve_payload=$(jq -nc --arg repository "$remote" --arg name "$project_name" '{repository:$repository,name:$name}')
  project=$(printf '%s' "$resolve_payload" | curl -fsS -H "X-MemDock-Write-Secret: $MEMDOCK_WRITE_SECRET" -H 'Content-Type: application/json' -d @- "$MEMDOCK_URL/api/v1/projects/resolve")
  project_id=$(printf '%s' "$project" | jq -er '.project_id')
else
  lookup_project >/dev/null || exit 1
fi
if [ -z "${MEMDOCK_PROJECT_ID:-}" ]; then
  mkdir -p "$binding_dir"
  printf '%s' "$project_id" > "$binding_file"
fi
save_memory project_id "$project_id"
