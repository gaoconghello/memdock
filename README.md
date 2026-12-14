# MemDock

English | [简体中文](README.zh-CN.md)

**Current version: 0.1**

MemDock is a shared long-term memory service for coding agents. It provides a Go/SQLite HTTP API, an MCP Streamable HTTP endpoint, and a web management UI. Agent scripts require explicit interactive confirmation for writes. Production deployment acceptance and mobile access remain outstanding.

## Features

- **Project auto-identification**: Git remotes resolve to projects automatically, so memories are grouped and isolated per project and shared across devices and agents; repositories can be bound/unbound and projects merged.
- **Long-term memory management**: create, update (with revision history), soft-delete, restore, and permanent-delete; each memory carries a title, content, category, tags, source, and timestamps.
- **Full-text search tuned for Chinese**: SQLite FTS5 `trigram` tokenizer with keyword fallback handles Chinese phrases, mixed Chinese/English queries, and technical abbreviations; BM25 ranking, category/tag filters, current project plus shared libraries by default, and a small default result set (top 5) to avoid polluting the agent's context.
- **Project memories and shared libraries**: project memories belong directly to their project, with no project library to create or select; shared libraries hold only cross-project memory, and multiple shared libraries are supported.
- **User-driven writes**: the server never summarizes sessions on its own — save/update/delete are triggered explicitly by the user; recall is on explicit request unless the user opts in for a specific project.
- **Three access channels**: REST API under `/api/v1`, MCP Streamable HTTP at `/mcp` (memory tools including `memory_search`, `memory_save`, `memory_list`, and `memory_get`, plus `project_list`, `project_lookup`, `project_resolve`, and `project_info`), and Codex/Pi Agent Skills (`mem-save`, `mem-search`).
- **Web management UI**: dashboard, project management (rename, bind/unbind repositories, merge, delete), memory management (search, filter, edit, delete/restore), and system status.
- **Two security modes**: `private` for trusted networks with unauthenticated reads and shared-secret API/MCP writes; `secure` requires HTTPS and the shared secret for all requests except health checks.
- **Lightweight single-service deployment**: one Go binary + SQLite, no external database, no embedding/AI model service; Docker/Compose with persistent volume, health check, and built-in backup/restore.

Current memory ownership model: project memories belong directly to a project, while shared libraries hold only shared memories. Searches default to the current project's memories plus all shared libraries, and multiple shared libraries remain supported. When upgrading an existing database, memories in project libraries become direct project memories with their IDs, content, tags, status, revision history, and search index preserved; shared libraries and their memories are unchanged.

## Quick Start

Requires Go 1.24+:

```sh
MEMDOCK_MODE=private MEMDOCK_DB_PATH=./data/memdock.db go run ./cmd/server
```

Once running:

- Health check: `GET /healthz` (no authentication)
- Management UI: `http://localhost:8080/`
- MCP endpoint: `http://localhost:8080/mcp`

Private mode is the default and keeps existing API/MCP automation contracts unchanged. Web Console management writes require an administrator session. Before first startup, set `MEMDOCK_ADMIN_PASSWORD` (at least 6 characters); the server stores a password hash in SQLite, and the password can later be changed in the Console. Private API/MCP reads remain unauthenticated, so keep the service on a trusted private network. Set `MEMDOCK_WRITE_SECRET` to a random value of at least 32 bytes for API/MCP writes. Ordinary HTTP does not encrypt passwords, session cookies, or data: use direct HTTPS on MemDock (`MEMDOCK_TLS_CERT`/`MEMDOCK_TLS_KEY`) or a trusted encrypted network; never use HTTP on an untrusted network. Private mode does not support TLS terminated at a reverse proxy; proxy-terminated TLS is supported only in Secure mode.

## Usage Example

A complete round trip in Private mode: start the server, save a decision from an agent session, and recall it in a later session.

**1. Start the server**

```sh
: "${MEMDOCK_ADMIN_PASSWORD:?Set a strong administrator password of at least 6 characters first}"
MEMDOCK_MODE=private MEMDOCK_WRITE_SECRET=$(openssl rand -hex 32) \
MEMDOCK_DB_PATH=./data/memdock.db go run ./cmd/server
```

**2. Save a memory (user explicitly triggers it)**

In a Pi/Codex session inside a Git repository, tell the agent what to remember (e.g. "记住刚才确定的登录方案"); the agent runs the `mem-save` skill, which calls:

```sh
MEMDOCK_URL=http://localhost:8080 ./scripts/mem-save.sh \
  "登录鉴权方案" \
  "项目采用 JWT 身份认证，刷新令牌存于 Redis，有效期 7 天。" \
  "auth,jwt"
```

The script shows a preview and asks for `y` in the terminal; the project is resolved automatically from the Git remote, and the server returns:

```json
{"id":"mem_xxx","project_id":"prj_xxx","title":"登录鉴权方案","created_at":"2026-..."}
```

Scripts require `curl` and `jq`.

**3. Recall it later**

To opt in, add a personal agent instruction allowing read-only MemDock searches for a specific project when complex work needs historical decisions. Remove it to opt out. Agents enforce this preference and must set `project_only:true` for automatic searches. It grants no write permission.

- Edit project names, descriptions and aliases in the console or PATCH `/api/v1/projects/{id}` with `name`, `description` or `aliases` (string array). Use `project_lookup` with `name` alone for exact names or aliases. On 409 ask the user to choose from `project_list`. Explicit IDs bypass local remotes. Otherwise check all remotes against the directory binding and stop on conflict.
- Search matches all space-separated terms across title, summary, body and tags. Exact title and field matches precede long-term BM25 ranking, project preference and freshness. Use `sort:"updated_at"` for newest first. Search and list both support exact `category` and `tag` filters. Do not combine `project_only:true` with a shared library ID.
- Keep `mem-project.sh` and `mem-read-scope.sh` with the scripts. Set `MEMDOCK_PROJECT_ID` or `MEMDOCK_REPOSITORY` for one invocation. Search/list filters include `MEMDOCK_PROJECT_ONLY=true`, `MEMDOCK_CATEGORY`, `MEMDOCK_TAG` and `MEMDOCK_KNOWLEDGE_BASE_ID`. Search accepts `MEMDOCK_SORT=updated_at`.
- Back up SQLite before upgrading. Startup migrates to schema 8 and rebuilds the search index transactionally. Older binaries cannot open the upgraded database. Refresh agent skills and MCP tool definitions.

In a new session — or from another device/agent using the same repository — the `mem-search` skill retrieves context:

```sh
MEMDOCK_URL=http://localhost:8080 ./scripts/mem-search.sh "JWT 身份认证"
```

```json
{
  "project_id": "prj_xxx",
  "results": [
    {
      "id": "mem_xxx",
      "title": "登录鉴权方案",
      "content": "项目采用 JWT 身份认证，刷新令牌存于 Redis，有效期 7 天。",
      "category": "",
      "project_id": "prj_xxx",
      "knowledge_base_id": "",
      "knowledge_base_name": "your-project",
      "knowledge_base_type": "project",
      "updated_at": "2026-..."
    }
  ]
}
```

**4. REST API / Web UI equivalents**

```sh
curl -s -X POST http://localhost:8080/api/v1/memories/search \
  -H 'Content-Type: application/json' \
  -d '{"repository":"https://github.com/you/your-repo.git","query":"JWT 身份认证","limit":5}'
```

Or open `http://localhost:8080/` to browse, edit, and delete memories in the browser.

In Secure mode, provide the shared `MEMDOCK_WRITE_SECRET` to the client. Writes occur directly after the script's explicit user confirmation.

## Configuration

All configuration is done through environment variables:

| Variable | Mode | Description |
| --- | --- | --- |
| `MEMDOCK_ADDR` | all | Listen address, default `:8080`. |
| `MEMDOCK_DB_PATH` | all | SQLite database path, default `memdock.db`. |
| `MEMDOCK_MODE` | all | `private` (default) or `secure`. |
| `MEMDOCK_ADMIN_PASSWORD` | private | Initial Private Console administrator password, at least 6 characters; only used when the database has no administrator credential. Inject via deployment environment; do not commit or log it. Password hash and sessions persist in SQLite. |
| `MEMDOCK_WRITE_SECRET` | all | At least 32 bytes. Required in Secure mode for all access except `/healthz`; in Private mode protects API/MCP writes. Send `X-MemDock-Write-Secret`; Bearer or Basic username `memdock` are also accepted. Anyone holding it can read/write in Secure mode. |
| `MEMDOCK_TLS_CERT`, `MEMDOCK_TLS_KEY` | all | When set as a pair, the service serves HTTPS directly. |
| `MEMDOCK_TRUST_PROXY_TLS` | secure | `true` to trust proxy-terminated TLS; must also set `MEMDOCK_TRUST_PROXY_CIDRS` (comma-separated CIDRs). The service verifies that the connection source IP is inside the trusted CIDRs and that `X-Forwarded-Proto` is exactly `https`. The proxy must still strip client-supplied forwarding headers and rewrite them; never let untrusted sources reach the backend port directly. Private mode does not support TLS termination at a proxy. |

The Private Web Console uses a random HttpOnly, SameSite=Strict session cookie and CSRF tokens. Secure mode requires the shared secret for browser access too; use HTTP Basic username `memdock` and the secret as password. Secure browser writes reject cross-origin `Origin` and `Sec-Fetch-Site` requests to mitigate CSRF; non-browser clients without browser-origin headers remain supported. Existing `MEMDOCK_APPROVAL_KEY`, HMAC signatures, separate read/write tokens, ACL files, and Ed25519 approval setup are no longer used.

### Secure mode authentication

Secure startup requires a `MEMDOCK_WRITE_SECRET` of at least 32 bytes and direct TLS certificates or a trusted TLS proxy boundary. `/healthz` is the only unauthenticated route. All REST, MCP, Console, and backup requests require the same secret. A secret holder can perform all operations; project isolation remains data-level, not user ACL-based.

Separate Secure read/write tokens, project ACLs, and Admin tokens have been removed. Configure one `MEMDOCK_WRITE_SECRET` for the single trusted operator/client.

### Secure writes

Secure clients can write directly after explicit user intent; there is no separate approval CLI or per-write signature. Legacy approval request files and `keygen` / `approve-request` commands are unsupported.

Private mode leaves reads unauthenticated and requires the same secret for API/MCP writes; Console writes retain the administrator session.

## Docker / Compose

The repository ships [.env.example](.env.example). Compose reads the root `.env` automatically; configure `MEMDOCK_WRITE_SECRET` (at least 32 bytes) and, for Private Console, an initial `MEMDOCK_ADMIN_PASSWORD`. Never commit credentials.

```sh
# Configure one shared write secret; keep it safe and uncommitted.
umask 077
cp .env.example .env
# Edit .env: set MEMDOCK_ADMIN_PASSWORD to a strong password (12+ characters),
# and set MEMDOCK_WRITE_SECRET to the value produced by:
openssl rand -hex 32
docker compose up -d --build
docker compose ps
docker compose logs -f memdock
```

For Secure mode, set `MEMDOCK_MODE=secure`, configure `MEMDOCK_WRITE_SECRET`, and provide TLS directly or configure a trusted proxy TLS boundary. The old ACL and token configuration is obsolete. When using `docker run --env-file .env` directly, server environment variables in the file pass into the container; Compose-specific port and mount variables still need separate `-p`, `-v`, and similar flags.

By default the service is published only to the host's `127.0.0.1:8080`, the container runs as non-root UID/GID 10001, and SQLite lives in the persistent volume `memdock-data`. For Private mode, use direct TLS configured on MemDock or access its HTTP listener only through a trusted encrypted network such as the Tailnet; do not use `tailscale serve` or another TLS-terminating proxy for the Private Console, because Private mode accepts HTTPS origins/cookies only when TLS reaches the server directly. Secure mode supports a trusted TLS-terminating proxy as described below. Never publish the default HTTP port to the public internet.

### TLS options for Secure mode

Secure may terminate TLS at a trusted reverse proxy: ensure only the proxy reaches the backend, set `MEMDOCK_TRUST_PROXY_TLS=true` and `MEMDOCK_TRUST_PROXY_CIDRS` to the proxy source CIDRs. The proxy must override forwarding headers. Alternatively provide `MEMDOCK_TLS_CERT` and `MEMDOCK_TLS_KEY` for direct TLS.

### Secure setup

Configure `MEMDOCK_MODE=secure`, set a random `MEMDOCK_WRITE_SECRET` of at least 32 bytes, and configure direct TLS or a trusted TLS proxy boundary. Give this secret only to clients authorized for all Secure operations. Secure Web, REST, MCP, and scripts authenticate with the same secret and perform direct writes after explicit user intent. Old approval CLI, token, public-key and ACL configuration is unsupported.



Write scripts require an interactive terminal and explicit `y` confirmation before making changes. MCP clients must attach `X-MemDock-Write-Secret` to `/mcp` requests.

```json
{"project_id":"PROJECT_ID","title":"user-confirmed title","content":"user-confirmed content"}
```



## Agent Skills

`skills/mem-save` and `skills/mem-search` carry skill metadata recognized by Codex/Pi. Pi loads them via `pi --skill /path/to/memdock/skills/mem-search/SKILL.md` (or `mem-save/SKILL.md`). The Codex CLI loads skills from `$CODEX_HOME/skills`, default `~/.codex/skills`; symlink this repository's skill directories:

```sh
codex_skills_dir="${CODEX_HOME:-$HOME/.codex}/skills"
mkdir -p "$codex_skills_dir"
ln -s /path/to/memdock/skills/mem-search "$codex_skills_dir/mem-search"
ln -s /path/to/memdock/skills/mem-save "$codex_skills_dir/mem-save"
```

### Configuring the Skill connection

The scripts talk to the server through `MEMDOCK_URL`; it has no default and must be visible to the agent's shell. Set it to the server's IP/port or hostname:

```sh
# Same machine:
export MEMDOCK_URL=http://127.0.0.1:8080
# LAN / another device (direct `go run` listens on all interfaces; Compose publishes 127.0.0.1 only):
export MEMDOCK_URL=http://192.168.1.10:8080
# Tailscale / domain with HTTPS:
export MEMDOCK_URL=https://memdock.example
```

Launch the agent with `MEMDOCK_URL` and `MEMDOCK_WRITE_SECRET` set (Secure mode uses the secret for reads and writes). Write scripts require interactive `y` confirmation. Project saves can use `MEMDOCK_PROJECT_ID` or `MEMDOCK_REPOSITORY`.

For an explicit shared save, `memory_save` and `POST /api/v1/memories` accept either form without a project ID or Git checkout.

| Target | Example request | Per-call variable for `mem-save.sh` |
| --- | --- | --- |
| Sole shared library | `{"scope":"shared","title":"Title","content":"Body"}` | `MEMDOCK_SCOPE=shared` |
| Specific shared library | `{"knowledge_base_id":"kb_xxx","title":"Title","content":"Body"}` | `MEMDOCK_KNOWLEDGE_BASE_ID=kb_xxx` |

Use `scope:"shared"` without either ID. It returns 404 if no library exists and 409 if multiple libraries exist. In the latter case, use `knowledge_base_list` to confirm the target ID with the user. Project saves, updates and deletes still require a verified project ID.

## API & Clients

Health check: `GET /healthz`; management UI: `/`; MCP: `/mcp`. Secure requires `X-MemDock-Write-Secret` on all requests except health checks. Private reads remain unauthenticated; API/MCP writes require that header.

### MCP client configuration

Point the MCP client at the Streamable HTTP endpoint `/mcp` on the same server. Nothing needs to be installed client-side — the MemDock server itself is the MCP server. Private reads need no credential; API/MCP writes require `X-MemDock-Write-Secret`. Secure mode requires that header for every route except `/healthz`.

`memory_search` and `memory_list` return lightweight metadata (ID, title, summary, source, tags) instead of full content; search adds a bounded snippet around the match, and list adds an `excerpt` only for older memories without a summary. `memory_list` defaults to 20 items and accepts `limit` (maximum 50) plus the returned `next_cursor` as `cursor`. Call `memory_get` with `id` and the same scope, including any `project_only` setting. `memory_save` and `memory_update` accept an optional agent-written `summary` (up to 500 bytes); changing content without a new summary clears the old one.

For project identification, the client determines its own Git remote and can pass `repository` directly on reads or use `project_lookup` to verify a binding. For multiple remotes, look up each with repository alone. Ignore only 404 REPOSITORY_NOT_BOUND. Read the sole distinct bound project if consistent with any directory binding. Ask if none match or bindings conflict. On Pi connection failure try mcp({connect:"memdock"}) once, then stop if unavailable. Never bypass failures with shell commands. A checkout without a remote needs a binding or explicit user selection. Outside Git, use the directory binding or, if unbound, the physical folder basename as project_name for a unique exact match. Ask on ambiguity or conflict. Never use a fixed default or iterate through projects and libraries. Private mode reads are unauthenticated and writes require the shared secret. Secure mode requires the same shared secret on all requests.

Pi:

```sh
pi mcp add memdock --url http://127.0.0.1:8080/mcp
# Secure mode also configures X-MemDock-Write-Secret in the MCP client's headers.
```

The command writes the user-level `~/.pi/agent/mcp.json` (all projects); add `-l` to write the project-level `.pi/mcp.json` instead (trusted projects only). With pi-mcp-adapter, merge these fields into the existing `mcpServers.memdock` entry and retain the URL and headers. After updating the server and restarting Pi, run `/mcp-adapter reconnect memdock`. Pi 1.10.0 with pi-mcp-adapter 7.0.1 reads `toolExposure` from Pi’s `mcp.json` and ignores the adapter-specific `directTools` there. Use tool discovery for tool names and `memory_search` for topics.

```json
{
  "description": "Use memory_list for recent entries and inventories. For a full project overview use project_only=true, limit=50 and follow next_cursor until absent. Use memory_search for specific topics with 1-3 keywords, stopping on a relevant hit (up to 3 sequential attempts per topic). Use memory_get for requested IDs or missing details. Unless explicitly scoped, use the current Git remote and binding. Only outside Git without a binding use the folder basename as project_name. Never iterate projects or libraries. For reads, use scope=shared only for explicitly requested public knowledge. Writes require explicit authorization. For shared saves use scope=shared or knowledge_base_id without a project.",
  "toolExposure": {
    "project_lookup": "direct",
    "project_list": "direct",
    "knowledge_base_list": "direct",
    "memory_search": "direct",
    "memory_list": "direct",
    "memory_get": "direct"
  }
}
```

For Pi with pi-mcp-adapter, install the local directory guard from the repository root in PowerShell and restart Pi. It supplies scope parameters and blocks mismatched reads. It does not trigger searches. Project searches still include shared results unless project_only is true.

```powershell
New-Item -ItemType Directory -Force "$HOME/.pi/agent/extensions" | Out-Null
Copy-Item extensions/memdock-directory.ts "$HOME/.pi/agent/extensions/"
```

### Read scopes

Search, list and get accept an existing ID, a `project_name` (exact name or alias), a bound Git `repository`, or an exact `knowledge_base_name` directly. For example, `memory_search({"knowledge_base_name":"ops","query":"openclaw"})` searches only that library. Pass `scope:"shared"` alone as scope only when the user requests all shared libraries. This excludes project data. Never fall back to shared search without authorization.

A project includes shared libraries unless `project_only:true`. A repository plus a bound project ID must agree. Do not combine a project name with other project selectors or a library name with its ID. When a project and library are provided both must exist and only the library is read. Follow `hint` for scope errors and ask the user to choose from `candidates` on 409. Client-side validation can occur before a request reaches the server.

Search and list scripts also accept `MEMDOCK_PROJECT_NAME`, `MEMDOCK_KNOWLEDGE_BASE_NAME` or `MEMDOCK_SCOPE=shared` per invocation. Use curl 7.76+ for `--fail-with-body`.

For Private-mode writes via MCP, add the write key header in `~/.pi/agent/mcp.json`:

```json
{
  "mcpServers": {
    "memdock": {
      "url": "http://100.79.6.101:18080/mcp",
      "headers": { "X-MemDock-Write-Secret": "<MEMDOCK_WRITE_SECRET>" }
    }
  }
}
```

Codex (`~/.codex/config.toml` for all projects, or `.codex/config.toml` in a trusted project):

```toml
[mcp_servers.memdock]
url = "http://127.0.0.1:8080/mcp"
# Secure mode requires the secret on every request; Private mode requires it for writes.
http_headers = { X-MemDock-Write-Secret = "<MEMDOCK_WRITE_SECRET>" }
```

## SQLite Backup & Restore

A consistent snapshot can be downloaded from `GET /api/v1/backup`. Secure mode requires the shared secret; the endpoint creates a standalone snapshot with SQLite `VACUUM INTO` and runs `integrity_check` before returning it.

Before restoring, save a full snapshot via the backup API, then stop the service and preserve the original database directory (including any WAL/SHM sidecars):

```sh
curl --fail --cacert trusted-ca.pem -H "X-MemDock-Write-Secret: $MEMDOCK_WRITE_SECRET" \
  https://memdock.example/api/v1/backup -o ./before-restore.sqlite
docker compose stop memdock
docker compose cp memdock:/data ./before-restore-data
# Put the backup to restore somewhere the container can read, then:
docker compose run --rm -v "$PWD:/restore:ro" memdock restore /restore/backup.sqlite /data/memdock.db
docker compose up -d memdock
```

`restore` runs `VACUUM INTO` on the source database inside a `0700` staging directory in the target directory, validates SQLite integrity, MemDock tables/columns/indexes/triggers, and the supported schema version before installing. It requires the service to be stopped; the old main database, `-wal`, and `-shm` files are first moved aside in the same directory, installation failure rolls back, and success cleans up the old files, so an old WAL is never applied to a new main database. After restoring, check container health, project/memory data, and logs; backup files must be stored encrypted as sensitive data and restore drills must be performed regularly. Whether the Compose commands can access the named volume with a given Docker Compose version should be confirmed in the deployment environment; the same image can also be invoked on the host with the data volume mounted directly.

## Verification

```sh
go test ./...
go vet ./...
go build ./cmd/server
git diff --check
```

AMD64/ARM64 image builds are available via:

```sh
docker buildx build --platform linux/amd64,linux/arm64 -t memdock:local .
```

Stage 4 verification environment, uncovered items, and security authorization blockers for this repository are recorded in `docs/tasks/04-部署安全与交付.md` and `docs/待确认问题.md`. Image builds, Tailscale multi-device, proxy TLS, backup/restore production drills, and user acceptance are not considered deployment-accepted until verified.
