#!/bin/sh
# Sourced by save, list and search. Only perform read-only lookups here.
# Strip embedded credentials and URL parameters before transmitting a remote.
clean_remote() {
  printf '%s' "$1" | sed -E 's!^((https?|ssh)://)[^/]*@!\1!; s!^[^/:]+@!!; s![?#].*$!!'
}
lookup_project() {
  jq -nc --arg repository "$remote" --arg project_id "$project_id" \
    '{repository:$repository} + (if $project_id=="" then {} else {project_id:$project_id} end)' |
    curl -fsS -H "X-MemDock-Write-Secret: ${MEMDOCK_WRITE_SECRET:-}" -H 'Content-Type: application/json' -d @- "$MEMDOCK_URL/api/v1/projects/lookup"
}

# Only fall back to a directory name when this is genuinely outside Git.
if ! repo=$(git rev-parse --show-toplevel 2>/dev/null); then
  error=$(LC_ALL=C git rev-parse --show-toplevel 2>&1 || true)
  case "$error" in
    "fatal: not a git repository"*) repo="" ;;
    *) echo "Cannot determine Git root. Check Git or explicitly select a project." >&2; exit 1 ;;
  esac
fi
binding_path=${repo:-$(pwd -P)}
project_name=${MEMDOCK_PROJECT_NAME:-$(basename "$binding_path")}
project_id=${MEMDOCK_PROJECT_ID:-}
remote=""
# Explicit targets never inherit this checkout's repository or change its binding.
if [ -n "$project_id" ]; then return 0; fi

if command -v sha256sum >/dev/null 2>&1; then
  binding_key=$(printf '%s' "$binding_path" | sha256sum | cut -c1-32)
elif command -v shasum >/dev/null 2>&1; then
  binding_key=$(printf '%s' "$binding_path" | shasum -a 256 | cut -c1-32)
else
  echo "sha256sum or shasum is required for stable local project binding" >&2; exit 1
fi
binding_dir=${XDG_CONFIG_HOME:-$HOME/.config}/memdock/projects
binding_file=$binding_dir/$binding_key
if [ -f "$binding_file" ]; then project_id=$(cat "$binding_file"); fi
if [ -n "${MEMDOCK_REPOSITORY:-}" ]; then
  remote=$(clean_remote "$MEMDOCK_REPOSITORY")
elif [ -n "$repo" ]; then
  remotes=$(git -C "$repo" remote)
  count=$(printf '%s\n' "$remotes" | sed '/^$/d' | wc -l | tr -d ' ')
  if [ "$count" -eq 1 ]; then
    remote=$(git -C "$repo" remote get-url "$remotes")
    remote=$(clean_remote "$remote")
  elif [ "$count" -gt 1 ]; then
    matched_remote=""
    # For reads, look up each remote alone. A combined repository/ID lookup
    # returns the same 404 for mismatches as it does for an unbound remote.
    while IFS= read -r remote_name; do
      remote=$(git -C "$repo" remote get-url "$remote_name")
      remote=$(clean_remote "$remote")
      if [ "$memdock_read_only" = true ]; then
        reply=$(jq -nc --arg repository "$remote" '{repository:$repository}' |
          curl -sS -w '%{http_code}' -H "X-MemDock-Write-Secret: ${MEMDOCK_WRITE_SECRET:-}" -H 'Content-Type: application/json' -d @- "$MEMDOCK_URL/api/v1/projects/lookup") || exit 1
        body=${reply%???}
        case "${reply#"$body"}" in
          404) if printf '%s' "$body" | jq -e '.code=="REPOSITORY_NOT_BOUND"' >/dev/null; then continue; fi
               echo "Repository lookup failed (404)." >&2; exit 1 ;;
          200) candidate=$(printf '%s' "$body" | jq -er '.project_id | select(type=="string" and length>0)') || exit 1 ;;
          *) echo "Repository lookup failed. Stop and check the connection or credentials." >&2; exit 1 ;;
        esac
        if [ -n "$project_id" ] && [ "$candidate" != "$project_id" ]; then
          echo "conflicting remotes or directory binding; select MEMDOCK_PROJECT_ID" >&2; exit 1
        fi
        matched_remote=$remote
        project_id=$candidate
        continue
      fi
      project=$(lookup_project) || { echo "conflicting or unknown remotes; select MEMDOCK_REPOSITORY or MEMDOCK_PROJECT_ID" >&2; exit 1; }
      project_id=$(printf '%s' "$project" | jq -er '.project_id')
    done <<EOF
$remotes
EOF
    if [ "$memdock_read_only" = true ]; then
      [ -n "$matched_remote" ] || { echo "No bound remote. Select MEMDOCK_PROJECT_ID." >&2; exit 1; }
      remote=$matched_remote
    fi
  fi
fi
