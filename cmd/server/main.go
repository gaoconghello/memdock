package main

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

type app struct {
	db                *sql.DB
	writeSecret       []byte
	trustedProxyCIDRs []*net.IPNet
	mode              string
}

type apiError struct {
	Error string `json:"error"`
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		db, err := sql.Open("sqlite", env("MEMDOCK_DB_PATH", "memdock.db"))
		if err != nil {
			log.Fatal(err)
		}
		defer db.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := db.PingContext(ctx); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "restore" {
		if len(os.Args) != 4 {
			log.Fatal("usage: memdock-server restore BACKUP.sqlite DATABASE.sqlite")
		}
		if err := restoreDatabase(os.Args[2], os.Args[3]); err != nil {
			log.Fatal(err)
		}
		return
	}
	addr := env("MEMDOCK_ADDR", ":8080")
	dbPath := env("MEMDOCK_DB_PATH", "memdock.db")
	mode := env("MEMDOCK_MODE", "private")
	writeSecret := []byte(os.Getenv("MEMDOCK_WRITE_SECRET"))
	tlsCert, tlsKey := os.Getenv("MEMDOCK_TLS_CERT"), os.Getenv("MEMDOCK_TLS_KEY")
	proxyTLS := os.Getenv("MEMDOCK_TRUST_PROXY_TLS") == "true"
	var trustedProxyCIDRs []*net.IPNet
	if proxyTLS {
		var proxyErr error
		trustedProxyCIDRs, proxyErr = parseTrustedProxyCIDRs(os.Getenv("MEMDOCK_TRUST_PROXY_CIDRS"))
		if proxyErr != nil {
			log.Fatal(proxyErr)
		}
	} else if os.Getenv("MEMDOCK_TRUST_PROXY_CIDRS") != "" {
		log.Fatal("MEMDOCK_TRUST_PROXY_CIDRS requires MEMDOCK_TRUST_PROXY_TLS=true")
	}
	if mode != "private" && mode != "secure" {
		log.Fatal("MEMDOCK_MODE must be private or secure")
	}
	if mode == "secure" && len(writeSecret) < 32 {
		log.Fatal("secure mode requires MEMDOCK_WRITE_SECRET of at least 32 bytes")
	}
	if (tlsCert == "") != (tlsKey == "") || (mode == "secure" && tlsCert == "" && !proxyTLS) {
		log.Fatal("secure mode requires both MEMDOCK_TLS_CERT/MEMDOCK_TLS_KEY or MEMDOCK_TRUST_PROXY_TLS=true")
	}
	if mode == "private" && proxyTLS {
		log.Fatal("MEMDOCK_TRUST_PROXY_TLS is only valid in secure mode")
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		log.Fatal(err)
	}
	for _, statement := range []string{"PRAGMA foreign_keys=ON", "PRAGMA journal_mode=WAL", "PRAGMA busy_timeout=5000"} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			log.Fatal(err)
		}
	}
	if err := migrate(ctx, db); err != nil {
		log.Fatal(err)
	}
	if mode == "private" {
		if password := os.Getenv("MEMDOCK_ADMIN_PASSWORD"); password != "" && !validAdminPassword(password) {
			log.Fatal("MEMDOCK_ADMIN_PASSWORD must be at least 6 characters")
		}
		if err := (&app{db: db}).initializeAdmin(ctx, os.Getenv("MEMDOCK_ADMIN_PASSWORD")); err != nil {
			log.Fatal("could not initialize administrator credential")
		}
	}
	a := &app{db: db, writeSecret: writeSecret, trustedProxyCIDRs: trustedProxyCIDRs, mode: mode}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", a.health)
	mux.HandleFunc("GET /api/v1/admin/status", a.adminStatus)
	mux.HandleFunc("POST /api/v1/admin/login", a.adminLogin)
	mux.HandleFunc("POST /api/v1/admin/logout", a.adminLogout)
	mux.HandleFunc("POST /api/v1/admin/password", a.adminChangePassword)
	mux.HandleFunc("GET /api/v1/backup", a.backup)
	mux.HandleFunc("GET /", a.webIndex)
	mux.HandleFunc("GET /api/v1/status", a.systemStatus)
	mux.HandleFunc("POST /mcp", a.mcp)
	mux.HandleFunc("GET /api/v1/projects", a.listProjects)
	mux.HandleFunc("PATCH /api/v1/projects/{id}", a.renameProject)
	mux.HandleFunc("POST /api/v1/projects/lookup", a.lookupProject)
	mux.HandleFunc("POST /api/v1/projects/resolve", a.resolveProject)
	mux.HandleFunc("POST /api/v1/knowledge-bases", a.createKnowledgeBase)
	mux.HandleFunc("POST /api/v1/memories", a.createMemory)
	mux.HandleFunc("POST /api/v1/memories/search", a.searchMemories)
	mux.HandleFunc("GET /api/v1/projects/{id}", a.projectDetail)
	mux.HandleFunc("GET /api/v1/projects/{id}/memories", a.listProjectMemories)
	mux.HandleFunc("POST /api/v1/projects/{id}/repositories", a.bindRepository)
	mux.HandleFunc("PATCH /api/v1/projects/{id}/repositories", a.updateRepositoryBinding)
	mux.HandleFunc("DELETE /api/v1/projects/{id}/repositories", a.unbindRepository)
	mux.HandleFunc("DELETE /api/v1/projects/{id}", a.deleteProject)
	mux.HandleFunc("POST /api/v1/projects/{id}/merge", a.mergeProject)
	mux.HandleFunc("GET /api/v1/knowledge-bases", a.listKnowledgeBases)
	mux.HandleFunc("PATCH /api/v1/knowledge-bases/{id}", a.updateKnowledgeBase)
	mux.HandleFunc("DELETE /api/v1/knowledge-bases/{id}", a.deleteKnowledgeBase)
	mux.HandleFunc("GET /api/v1/memories", a.listMemories)
	mux.HandleFunc("GET /api/v1/memories/{id}", a.getMemory)
	mux.HandleFunc("PATCH /api/v1/memories/{id}", a.updateMemory)
	mux.HandleFunc("POST /api/v1/memories/{id}/move", a.moveMemory)
	mux.HandleFunc("DELETE /api/v1/memories/{id}", a.deleteMemory)
	mux.HandleFunc("POST /api/v1/memories/{id}/restore", a.restoreMemory)
	mux.HandleFunc("DELETE /api/v1/memories/{id}/permanent", a.permanentlyDeleteMemory)
	mux.HandleFunc("GET /api/v1/memories/{id}/history", a.memoryHistory)
	log.Printf("MemDock listening on %s (mode=%s)", addr, mode)
	server := &http.Server{Addr: addr, Handler: a.authenticate(a.adminSessionMiddleware(mux)), ReadHeaderTimeout: 10 * time.Second}
	if tlsCert != "" {
		log.Fatal(server.ListenAndServeTLS(tlsCert, tlsKey))
	}
	log.Fatal(server.ListenAndServe())
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func migrate(ctx context.Context, db *sql.DB) error {
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > 8 {
		return fmt.Errorf("database schema version %d is newer than supported", version)
	}
	if version == 0 {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		statements := []string{
			`CREATE TABLE projects (id TEXT PRIMARY KEY, name TEXT NOT NULL, created_at TEXT NOT NULL)`,
			`CREATE TABLE repositories (canonical TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE)`,
			`CREATE TABLE knowledge_bases (id TEXT PRIMARY KEY, project_id TEXT REFERENCES projects(id) ON DELETE CASCADE, name TEXT NOT NULL, kind TEXT NOT NULL CHECK(kind IN ('project','shared')), is_default INTEGER NOT NULL DEFAULT 0 CHECK(is_default IN (0,1)), created_at TEXT NOT NULL, CHECK((kind='project' AND project_id IS NOT NULL) OR (kind='shared' AND project_id IS NULL)), CHECK(kind='project' OR is_default=0))`,
			`CREATE UNIQUE INDEX project_default_kb ON knowledge_bases(project_id) WHERE kind='project' AND is_default=1`,
			`CREATE TABLE memories (id TEXT PRIMARY KEY, knowledge_base_id TEXT NOT NULL REFERENCES knowledge_bases(id), title TEXT NOT NULL, content TEXT NOT NULL, category TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'active', created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
			`CREATE VIRTUAL TABLE memories_fts USING fts5(title, content, content='memories', content_rowid='rowid', tokenize='trigram')`,
			`CREATE TRIGGER memories_ai AFTER INSERT ON memories BEGIN INSERT INTO memories_fts(rowid,title,content) VALUES(new.rowid,new.title,new.content); END`,
			`CREATE TRIGGER memories_ad AFTER DELETE ON memories BEGIN INSERT INTO memories_fts(memories_fts,rowid,title,content) VALUES('delete',old.rowid,old.title,old.content); END`,
			`CREATE TRIGGER memories_au AFTER UPDATE ON memories BEGIN INSERT INTO memories_fts(memories_fts,rowid,title,content) VALUES('delete',old.rowid,old.title,old.content); INSERT INTO memories_fts(rowid,title,content) VALUES(new.rowid,new.title,new.content); END`,
			`CREATE INDEX memories_kb_status ON memories(knowledge_base_id,status,updated_at)`,
		}
		for _, statement := range statements {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=1"); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		version = 1
	}
	if version == 1 {
		version = 2
	}
	if version == 2 {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		for _, statement := range []string{
			`CREATE TABLE memory_tags (memory_id TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE, tag TEXT NOT NULL, PRIMARY KEY(memory_id,tag))`,
			`CREATE INDEX memory_tags_tag ON memory_tags(tag,memory_id)`,
			`CREATE TABLE memory_revisions (id INTEGER PRIMARY KEY AUTOINCREMENT, memory_id TEXT NOT NULL, title TEXT NOT NULL, content TEXT NOT NULL, category TEXT NOT NULL, status TEXT NOT NULL, tags_json TEXT NOT NULL DEFAULT '[]', updated_at TEXT NOT NULL, revised_at TEXT NOT NULL)`,
			`CREATE INDEX memory_revisions_memory ON memory_revisions(memory_id,id)`,
			`CREATE TABLE project_operations (id INTEGER PRIMARY KEY AUTOINCREMENT, source_project_id TEXT NOT NULL, target_project_id TEXT NOT NULL, action TEXT NOT NULL, created_at TEXT NOT NULL)`,
		} {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=3"); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		version = 3
	}
	if version == 3 {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		for _, statement := range []string{
			`CREATE TABLE admin_credentials (id INTEGER PRIMARY KEY CHECK(id=1), password_hash TEXT NOT NULL)`,
			`CREATE TABLE admin_sessions (token_hash TEXT PRIMARY KEY, csrf_hash TEXT NOT NULL, csrf_token TEXT NOT NULL, expires_at INTEGER NOT NULL)`,
			`CREATE INDEX admin_sessions_expiry ON admin_sessions(expires_at)`,
		} {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=4"); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		version = 4
	}
	if version == 4 {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `DROP TABLE IF EXISTS used_write_authorizations`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=5"); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		version = 5
	}
	if version == 5 {
		if err := migrateV6(ctx, db); err != nil {
			return err
		}
		version = 6
	}
	if version == 6 {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		// Summary is optional. Existing rows keep an empty summary and clients use a
		// bounded content preview until an agent supplies one.
		if _, err := tx.ExecContext(ctx, `ALTER TABLE memories ADD COLUMN summary TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=7"); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		version = 7
	}
	if version == 7 {
		return migrateV8(ctx, db)
	}
	return nil
}

// Keep the external-content FTS table synchronized with normalized tags.
// Rebuild once so existing summaries and tags are immediately searchable.
func migrateV8(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, stmt := range []string{
		`ALTER TABLE projects ADD COLUMN description TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE projects ADD COLUMN aliases TEXT NOT NULL DEFAULT '[]'`,
		`DROP TRIGGER memories_ai`, `DROP TRIGGER memories_ad`, `DROP TRIGGER memories_au`, `DROP TABLE memories_fts`,
		`ALTER TABLE memories ADD COLUMN indexed_tags TEXT NOT NULL DEFAULT ''`,
		`UPDATE memories SET indexed_tags=coalesce((SELECT group_concat(tag,char(10)) FROM memory_tags WHERE memory_id=memories.id),'')`,
		`CREATE VIRTUAL TABLE memories_fts USING fts5(title,content,summary,indexed_tags,content='memories',content_rowid='rowid',tokenize='trigram')`,
		`INSERT INTO memories_fts(memories_fts) VALUES('rebuild')`,
		`CREATE TRIGGER memories_ai AFTER INSERT ON memories BEGIN
 INSERT INTO memories_fts(rowid,title,content,summary,indexed_tags) VALUES(new.rowid,new.title,new.content,new.summary,new.indexed_tags); END`,
		`CREATE TRIGGER memories_ad AFTER DELETE ON memories BEGIN
 INSERT INTO memories_fts(memories_fts,rowid,title,content,summary,indexed_tags) VALUES('delete',old.rowid,old.title,old.content,old.summary,old.indexed_tags); END`,
		`CREATE TRIGGER memories_au AFTER UPDATE OF title,content,summary,indexed_tags ON memories BEGIN
 INSERT INTO memories_fts(memories_fts,rowid,title,content,summary,indexed_tags) VALUES('delete',old.rowid,old.title,old.content,old.summary,old.indexed_tags);
 INSERT INTO memories_fts(rowid,title,content,summary,indexed_tags) VALUES(new.rowid,new.title,new.content,new.summary,new.indexed_tags); END`,
		`CREATE TRIGGER tags_ai AFTER INSERT ON memory_tags BEGIN
 UPDATE memories SET indexed_tags=(SELECT group_concat(tag,char(10)) FROM memory_tags WHERE memory_id=new.memory_id) WHERE id=new.memory_id; END`,
		`CREATE TRIGGER tags_ad AFTER DELETE ON memory_tags BEGIN
 UPDATE memories SET indexed_tags=coalesce((SELECT group_concat(tag,char(10)) FROM memory_tags WHERE memory_id=old.memory_id),'') WHERE id=old.memory_id; END`,
		`CREATE TRIGGER tags_au AFTER UPDATE ON memory_tags BEGIN
 UPDATE memories SET indexed_tags=coalesce((SELECT group_concat(tag,char(10)) FROM memory_tags WHERE memory_id=memories.id),'') WHERE id IN (old.memory_id,new.memory_id); END`,
		`PRAGMA user_version=8`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// migrateV6 moves project knowledge-base memories to direct project ownership and
// leaves knowledge_bases as shared-only libraries. SQLite requires rebuilding both
// tables; foreign keys are disabled on the migration connection so dropping the old
// tables cannot cascade-delete memories.
func migrateV6(ctx context.Context, db *sql.DB) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var foreignKeys int
	if err := conn.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&foreignKeys); err != nil {
		return err
	}
	if foreignKeys == 1 {
		if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys=OFF`); err != nil {
			return err
		}
		defer func() { _, _ = conn.ExecContext(context.Background(), `PRAGMA foreign_keys=ON`) }()
	}
	var orphans int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM memories m LEFT JOIN knowledge_bases k ON k.id=m.knowledge_base_id WHERE k.id IS NULL`).Scan(&orphans); err != nil {
		return err
	}
	if orphans != 0 {
		return fmt.Errorf("cannot migrate %d memories with missing knowledge bases", orphans)
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	statements := []string{
		`CREATE TABLE knowledge_bases_v6 (id TEXT PRIMARY KEY, name TEXT NOT NULL, created_at TEXT NOT NULL)`,
		`INSERT INTO knowledge_bases_v6(id,name,created_at) SELECT id,name,created_at FROM knowledge_bases WHERE kind='shared'`,
		`CREATE TABLE memories_v6 (
			id TEXT PRIMARY KEY,
			project_id TEXT REFERENCES projects(id) ON DELETE CASCADE,
			knowledge_base_id TEXT REFERENCES knowledge_bases_v6(id) ON DELETE CASCADE,
			title TEXT NOT NULL,
			content TEXT NOT NULL,
			category TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'active',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			CHECK ((project_id IS NOT NULL AND knowledge_base_id IS NULL) OR (project_id IS NULL AND knowledge_base_id IS NOT NULL))
		)`,
		`INSERT INTO memories_v6(id,project_id,knowledge_base_id,title,content,category,status,created_at,updated_at)
		 SELECT m.id,
		        CASE WHEN k.kind='project' THEN k.project_id END,
		        CASE WHEN k.kind='shared' THEN m.knowledge_base_id END,
		        m.title,m.content,m.category,m.status,m.created_at,m.updated_at
		 FROM memories m JOIN knowledge_bases k ON k.id=m.knowledge_base_id`,
		`DROP TABLE memories`,
		`DROP TABLE knowledge_bases`,
		`ALTER TABLE knowledge_bases_v6 RENAME TO knowledge_bases`,
		`ALTER TABLE memories_v6 RENAME TO memories`,
		`CREATE INDEX memories_project_status ON memories(project_id,status,updated_at)`,
		`CREATE INDEX memories_kb_status ON memories(knowledge_base_id,status,updated_at)`,
		`CREATE TRIGGER memories_ai AFTER INSERT ON memories BEGIN INSERT INTO memories_fts(rowid,title,content) VALUES(new.rowid,new.title,new.content); END`,
		`CREATE TRIGGER memories_ad AFTER DELETE ON memories BEGIN INSERT INTO memories_fts(memories_fts,rowid,title,content) VALUES('delete',old.rowid,old.title,old.content); END`,
		`CREATE TRIGGER memories_au AFTER UPDATE ON memories BEGIN INSERT INTO memories_fts(memories_fts,rowid,title,content) VALUES('delete',old.rowid,old.title,old.content); INSERT INTO memories_fts(rowid,title,content) VALUES(new.rowid,new.title,new.content); END`,
		`INSERT INTO memories_fts(memories_fts) VALUES('rebuild')`,
		`PRAGMA user_version=6`,
	}
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	failed := rows.Next()
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if failed {
		return fmt.Errorf("memory ownership migration failed foreign key check")
	}
	return tx.Commit()
}

func (a *app) health(w http.ResponseWriter, r *http.Request) {
	if err := a.db.PingContext(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (a *app) renameProject(w http.ResponseWriter, r *http.Request) {
	if !a.verifyWriteSignature(w, r) {
		return
	}
	var req struct {
		Name        *string   `json:"name"`
		Description *string   `json:"description"`
		Aliases     *[]string `json:"aliases"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Name == nil && req.Description == nil && req.Aliases == nil {
		writeError(w, 400, "provide name, description or aliases")
		return
	}
	if req.Name != nil {
		*req.Name = strings.TrimSpace(*req.Name)
		if *req.Name == "" || len(*req.Name) > 200 {
			writeError(w, 400, "project name is required and must be <= 200 bytes")
			return
		}
	}
	if req.Description != nil {
		*req.Description = strings.TrimSpace(*req.Description)
	}
	var aliases any
	if req.Aliases != nil {
		clean := []string{}
		seen := map[string]bool{}
		for _, alias := range *req.Aliases {
			alias = strings.TrimSpace(alias)
			if alias == "" || len(alias) > 200 {
				writeError(w, 400, "alias must be nonempty and <= 200 bytes")
				return
			}
			if !seen[alias] {
				clean = append(clean, alias)
				seen[alias] = true
			}
		}
		encoded, _ := json.Marshal(clean)
		aliases = string(encoded)
	}
	var name string
	err := a.db.QueryRowContext(r.Context(), `UPDATE projects SET name=coalesce(?,name),description=coalesce(?,description),aliases=coalesce(?,aliases) WHERE id=? RETURNING name`, req.Name, req.Description, aliases, r.PathValue("id")).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, 404, "project not found")
		return
	}
	if err != nil {
		writeError(w, 500, "could not update project")
		return
	}
	writeJSON(w, 200, map[string]string{"id": r.PathValue("id"), "name": name})
}

func (a *app) listProjects(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.QueryContext(r.Context(), `SELECT id,name,description,aliases FROM projects ORDER BY name,id`)
	if err != nil {
		writeError(w, 500, "database error")
		return
	}
	defer rows.Close()
	projects := make([]map[string]any, 0)
	for rows.Next() {
		var id, name, description, aliases string
		if err := rows.Scan(&id, &name, &description, &aliases); err != nil {
			writeError(w, 500, "database error")
			return
		}
		projects = append(projects, map[string]any{"id": id, "name": name, "description": description, "aliases": json.RawMessage(aliases)})
	}
	if err := rows.Err(); err != nil {
		writeError(w, 500, "database error")
		return
	}
	writeJSON(w, 200, map[string]any{"projects": projects})
}

func (a *app) lookupProject(w http.ResponseWriter, r *http.Request) {
	var req resolveRequest
	if !decode(w, r, &req) {
		return
	}
	repo, err := normalizeRepository(req.Repository)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if name := strings.TrimSpace(req.Name); name != "" {
		if req.ProjectID != "" || repo != "" {
			writeError(w, 400, "use name alone")
			return
		}
		rows, err := a.db.QueryContext(r.Context(), `SELECT id,name FROM projects WHERE name=? COLLATE NOCASE OR EXISTS(SELECT 1 FROM json_each(projects.aliases) WHERE value=? COLLATE NOCASE) LIMIT 2`, name, name)
		if err != nil {
			writeError(w, 500, "database error")
			return
		}
		defer rows.Close()
		var id, matched string
		for rows.Next() {
			if id != "" {
				writeError(w, 409, "ambiguous project name or alias; choose from project_list")
				return
			}
			if err := rows.Scan(&id, &matched); err != nil {
				writeError(w, 500, "database error")
				return
			}
		}
		if rows.Err() != nil {
			writeError(w, 500, "database error")
			return
		}
		if id == "" {
			writeError(w, 404, "project not found")
			return
		}
		writeJSON(w, 200, map[string]string{"project_id": id, "name": matched, "repository": ""})
		return
	}
	if req.ProjectID == "" && repo == "" {
		writeError(w, 400, "repository, name or project_id is required")
		return
	}
	var id, name string
	if req.ProjectID != "" {
		id = req.ProjectID
		if err := a.db.QueryRowContext(r.Context(), `SELECT name FROM projects WHERE id=?`, id).Scan(&name); err != nil {
			writeError(w, 404, "project not found")
			return
		}
		if repo != "" {
			var bound string
			if err := a.db.QueryRowContext(r.Context(), `SELECT project_id FROM repositories WHERE canonical=?`, repo).Scan(&bound); err != nil || bound != id {
				writeError(w, 404, "repository is not bound to selected project")
				return
			}
		}
	} else {
		err = a.db.QueryRowContext(r.Context(), `SELECT p.id,p.name FROM projects p JOIN repositories x ON x.project_id=p.id WHERE x.canonical=?`, repo).Scan(&id, &name)
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, 404, "project is not resolved; explicitly initialize or bind it first")
			return
		}
		if err != nil {
			writeError(w, 500, "database error")
			return
		}
	}
	writeJSON(w, 200, map[string]string{"project_id": id, "name": name, "repository": repo})
}

type resolveRequest struct {
	Repository string `json:"repository"`
	Name       string `json:"name"`
	ProjectID  string `json:"project_id"`
}

func (a *app) resolveProject(w http.ResponseWriter, r *http.Request) {
	if !a.verifyWriteSignature(w, r) {
		return
	}
	var req resolveRequest
	if !decode(w, r, &req) {
		return
	}
	repo, err := normalizeRepository(req.Repository)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	name := strings.TrimSpace(req.Name)
	if repo == "" && name == "" && req.ProjectID == "" {
		writeError(w, 400, "repository, project name, or project_id is required")
		return
	}
	if req.ProjectID != "" {
		var projectName string
		if err := a.db.QueryRowContext(r.Context(), `SELECT name FROM projects WHERE id=?`, req.ProjectID).Scan(&projectName); err != nil {
			writeError(w, 404, "project not found")
			return
		}
		if repo != "" {
			var boundID string
			err := a.db.QueryRowContext(r.Context(), `SELECT project_id FROM repositories WHERE canonical=?`, repo).Scan(&boundID)
			if err == nil && boundID != req.ProjectID {
				writeError(w, 409, "repository is bound to another project")
				return
			}
			if errors.Is(err, sql.ErrNoRows) {
				if _, err = a.db.ExecContext(r.Context(), `INSERT INTO repositories(canonical,project_id) VALUES(?,?)`, repo, req.ProjectID); err != nil {
					writeError(w, 409, "could not bind repository")
					return
				}
			} else if err != nil {
				writeError(w, 500, "database error")
				return
			}
		}
		writeJSON(w, 200, map[string]string{"project_id": req.ProjectID, "name": projectName, "repository": repo})
		return
	}
	if name == "" {
		name = repo[strings.LastIndex(repo, "/")+1:]
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		writeError(w, 500, "database error")
		return
	}
	defer tx.Rollback()
	var id, projectName string
	err = sql.ErrNoRows
	if repo != "" {
		err = tx.QueryRowContext(ctx, `SELECT p.id,p.name FROM projects p JOIN repositories x ON x.project_id=p.id WHERE x.canonical=?`, repo).Scan(&id, &projectName)
	}
	if err == nil {
		writeJSON(w, 200, map[string]string{"project_id": id, "name": projectName, "repository": repo})
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		writeError(w, 500, "database error")
		return
	}
	id = makeID("prj")
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err = tx.ExecContext(ctx, `INSERT INTO projects(id,name,created_at) VALUES(?,?,?)`, id, name, now); err != nil {
		writeError(w, 500, "database error")
		return
	}
	if repo != "" {
		if _, err = tx.ExecContext(ctx, `INSERT INTO repositories(canonical,project_id) VALUES(?,?)`, repo, id); err != nil {
			writeError(w, 409, "repository is already bound to another project")
			return
		}
	}
	if err = tx.Commit(); err != nil {
		writeError(w, 500, "database error")
		return
	}
	writeJSON(w, 201, map[string]string{"project_id": id, "name": name, "repository": repo})
}

type createKnowledgeBaseRequest struct {
	ProjectID string `json:"project_id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
}

func (a *app) createKnowledgeBase(w http.ResponseWriter, r *http.Request) {
	if !a.verifyWriteSignature(w, r) {
		return
	}
	var req createKnowledgeBaseRequest
	if !decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 200 {
		writeError(w, 400, "a shared library name of at most 200 bytes is required")
		return
	}
	if req.Kind != "" && req.Kind != "shared" {
		writeError(w, 400, "only shared knowledge bases are supported")
		return
	}
	if req.ProjectID != "" {
		writeError(w, 400, "shared knowledge bases do not belong to a project")
		return
	}
	id := makeID("kb")
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := a.db.ExecContext(r.Context(), `INSERT INTO knowledge_bases(id,name,created_at) VALUES(?,?,?)`, id, req.Name, now); err != nil {
		writeError(w, 400, "could not create shared knowledge base")
		return
	}
	writeJSON(w, 201, map[string]string{"id": id, "name": req.Name, "kind": "shared"})
}

// verifyWriteSignature enforces the configured static write secret for API and MCP writes.
func (a *app) verifyWriteSignature(w http.ResponseWriter, r *http.Request) bool {
	if a.mode == "private" {
		if _, ok := sessionFromRequest(r); ok {
			return true
		}
	}
	provided := r.Header.Get("X-MemDock-Write-Secret")
	if len(a.writeSecret) < 32 || len(provided) != len(a.writeSecret) || subtle.ConstantTimeCompare([]byte(provided), a.writeSecret) != 1 {
		writeError(w, http.StatusUnauthorized, "valid X-MemDock-Write-Secret required")
		return false
	}
	return true
}

const (
	maxMemoryContentBytes = 128 * 1024
	maxMemorySummaryBytes = 500
	// memoryPreviewRunes bounds the fallback body preview and search snippet
	// returned by lightweight list/search projections.
	memoryPreviewRunes = 200
)

type createMemoryRequest struct {
	ProjectID       string   `json:"project_id"`
	KnowledgeBaseID string   `json:"knowledge_base_id"`
	Title           string   `json:"title"`
	Content         string   `json:"content"`
	Summary         string   `json:"summary"`
	Category        string   `json:"category"`
	Tags            []string `json:"tags"`
}

func (a *app) createMemory(w http.ResponseWriter, r *http.Request) {
	if !a.verifyWriteSignature(w, r) {
		return
	}
	var req createMemoryRequest
	if !decode(w, r, &req) {
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	req.Content = strings.TrimSpace(req.Content)
	req.Summary = strings.TrimSpace(req.Summary)
	if req.Title == "" || req.Content == "" || len(req.Title) > 300 || len(req.Content) > maxMemoryContentBytes {
		writeError(w, 400, fmt.Sprintf("title and content are required (title <= 300, content <= %d bytes)", maxMemoryContentBytes))
		return
	}
	if len(req.Summary) > maxMemorySummaryBytes {
		writeError(w, 400, fmt.Sprintf("summary must be <= %d bytes", maxMemorySummaryBytes))
		return
	}
	if req.ProjectID == "" {
		writeError(w, 400, "project_id is required")
		return
	}
	if !a.projectExists(w, r, req.ProjectID) {
		return
	}
	ctx := r.Context()
	kbID := strings.TrimSpace(req.KnowledgeBaseID)
	if kbID != "" && !a.sharedKnowledgeBaseExists(w, r, kbID) {
		return
	}
	tags := cleanTags(req.Tags)
	for _, tag := range tags {
		if len(tag) > 100 {
			writeError(w, 400, "tag must be <= 100 bytes")
			return
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	id := makeID("mem")
	var projectValue, kbValue any
	if kbID == "" {
		projectValue = req.ProjectID
	} else {
		kbValue = kbID
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		writeError(w, 500, "database error")
		return
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO memories(id,project_id,knowledge_base_id,title,content,summary,category,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`, id, projectValue, kbValue, req.Title, req.Content, req.Summary, req.Category, now, now); err != nil {
		writeError(w, 500, "could not save memory")
		return
	}
	for _, tag := range tags {
		if _, err := tx.ExecContext(ctx, `INSERT INTO memory_tags(memory_id,tag) VALUES(?,?)`, id, tag); err != nil {
			writeError(w, 500, "could not save memory tags")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		writeError(w, 500, "could not save memory")
		return
	}
	response := map[string]string{"id": id, "title": req.Title, "summary": req.Summary, "created_at": now, "project_id": "", "knowledge_base_id": ""}
	if kbID == "" {
		response["project_id"] = req.ProjectID
	} else {
		response["knowledge_base_id"] = kbID
	}
	writeJSON(w, 201, response)
}

func (a *app) sharedKnowledgeBaseExists(w http.ResponseWriter, r *http.Request, id string) bool {
	var exists int
	err := a.db.QueryRowContext(r.Context(), `SELECT 1 FROM knowledge_bases WHERE id=?`, id).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, 404, "shared knowledge base not found")
		return false
	}
	if err != nil {
		writeError(w, 500, "database error")
		return false
	}
	return true
}

type searchRequest struct {
	Category        string `json:"category"`
	Sort            string `json:"sort"`
	ProjectID       string `json:"project_id"`
	KnowledgeBaseID string `json:"knowledge_base_id"`
	Query           string `json:"query"`
	Tag             string `json:"tag"`
	Limit           int    `json:"limit"`
	ProjectOnly     bool   `json:"project_only"`
	View            string `json:"view"`
}
type searchResult struct {
	Tags              json.RawMessage `json:"tags"`
	ID                string          `json:"id"`
	Title             string          `json:"title"`
	Content           string          `json:"content,omitempty"`
	Summary           string          `json:"summary"`
	Snippet           string          `json:"snippet,omitempty"`
	Category          string          `json:"category"`
	ProjectID         string          `json:"project_id"`
	KnowledgeBaseID   string          `json:"knowledge_base_id"`
	KnowledgeBaseName string          `json:"knowledge_base_name"`
	KnowledgeBaseType string          `json:"knowledge_base_type"`
	UpdatedAt         string          `json:"updated_at"`
}

func (a *app) searchMemories(w http.ResponseWriter, r *http.Request) {
	var req searchRequest
	if !decode(w, r, &req) {
		return
	}
	req.Query = strings.TrimSpace(req.Query)
	if req.ProjectID == "" || req.Query == "" {
		writeError(w, 400, "project_id and query are required")
		return
	}
	if req.View != "" && req.View != "full" && req.View != "light" {
		writeError(w, 400, "view must be full or light")
		return
	}
	light := req.View == "light"
	if !a.projectExists(w, r, req.ProjectID) {
		return
	}
	if req.ProjectOnly && req.KnowledgeBaseID != "" {
		writeError(w, 400, "project_only cannot be combined with knowledge_base_id")
		return
	}
	if req.KnowledgeBaseID != "" && !a.sharedKnowledgeBaseExists(w, r, req.KnowledgeBaseID) {
		return
	}
	if req.Limit <= 0 || req.Limit > 20 {
		req.Limit = 5
	}
	if req.Sort != "" && req.Sort != "relevance" && req.Sort != "updated_at" {
		writeError(w, 400, "sort must be relevance or updated_at")
		return
	}
	terms := strings.Fields(req.Query)
	base, args := memorySearchSQL(req, terms)
	rows, err := a.db.QueryContext(r.Context(), base, args...)
	if err != nil {
		writeError(w, 400, "invalid search query")
		return
	}
	defer rows.Close()
	results := []searchResult{}
	for rows.Next() {
		var x searchResult
		var tags string
		if err := rows.Scan(&x.ID, &x.Title, &x.Content, &x.Summary, &x.Category, &x.ProjectID, &x.KnowledgeBaseID, &x.KnowledgeBaseName, &x.KnowledgeBaseType, &x.UpdatedAt, &tags); err != nil {
			writeError(w, 500, "database error")
			return
		}
		x.Tags = json.RawMessage(tags)
		if light {
			x.Snippet = memorySnippet(x.Content, terms, memoryPreviewRunes)
			x.Content = ""
		} else if len([]rune(x.Content)) > 1000 {
			x.Content = string([]rune(x.Content)[:1000])
		}
		results = append(results, x)
	}
	if err := rows.Err(); err != nil {
		writeError(w, 500, "database error")
		return
	}
	writeJSON(w, 200, map[string]any{"project_id": req.ProjectID, "results": results})
}

func memorySearchSQL(req searchRequest, terms []string) (string, []any) {
	// Keep long terms on the FTS index even in mixed queries such as "登录 JWT".
	var long, short []string
	for _, term := range terms {
		if utf8.RuneCountInString(term) < 3 {
			short = append(short, term)
		} else {
			long = append(long, quoteFTS(term))
		}
	}
	join := ""
	if len(long) > 0 {
		join = "JOIN memories_fts ON memories_fts.rowid=m.rowid"
	}
	base := `SELECT m.id,m.title,m.content,m.summary,m.category,coalesce(m.project_id,''),coalesce(m.knowledge_base_id,''),CASE WHEN m.knowledge_base_id IS NULL THEN coalesce(p.name,'') ELSE k.name END,CASE WHEN m.knowledge_base_id IS NULL THEN 'project' ELSE 'shared' END,m.updated_at,
 (SELECT json_group_array(tag) FROM (SELECT tag FROM memory_tags WHERE memory_id=m.id ORDER BY tag))
 FROM memories m ` + join + ` LEFT JOIN knowledge_bases k ON k.id=m.knowledge_base_id LEFT JOIN projects p ON p.id=m.project_id WHERE m.status='active' AND `
	args := []any{}
	if req.KnowledgeBaseID != "" {
		base += `m.knowledge_base_id=? AND `
		args = append(args, req.KnowledgeBaseID)
	} else if req.ProjectOnly {
		base += `m.project_id=? AND `
		args = append(args, req.ProjectID)
	} else {
		base += `(m.project_id=? OR m.knowledge_base_id IS NOT NULL) AND `
		args = append(args, req.ProjectID)
	}
	if tag := strings.TrimSpace(req.Tag); tag != "" {
		base += `EXISTS(SELECT 1 FROM memory_tags t WHERE t.memory_id=m.id AND t.tag=?) AND `
		args = append(args, tag)
	}
	if category := strings.TrimSpace(req.Category); category != "" {
		base += "m.category=? AND "
		args = append(args, category)
	}
	if len(long) > 0 {
		base += "memories_fts MATCH ? AND "
		args = append(args, strings.Join(long, " AND "))
	}
	for _, term := range short {
		base += `(instr(lower(m.title),lower(?)) OR instr(lower(m.content),lower(?)) OR instr(lower(m.summary),lower(?)) OR instr(lower(m.indexed_tags),lower(?))) AND `
		args = append(args, term, term, term, term)
	}
	base = strings.TrimSuffix(base, " AND ") + " ORDER BY "
	if req.Sort != "updated_at" {
		base += `(m.title=? COLLATE NOCASE) DESC, `
		args = append(args, req.Query)
		// Rank field matches before breaking ties by source and freshness.
		scores := make([]string, 0, len(terms))
		for _, term := range terms {
			scores = append(scores, `CASE WHEN instr(lower(m.title),lower(?)) THEN 4
 WHEN EXISTS(SELECT 1 FROM memory_tags t WHERE t.memory_id=m.id AND t.tag=? COLLATE NOCASE) THEN 3
 WHEN instr(lower(m.summary),lower(?)) THEN 2 ELSE 0 END`)
			args = append(args, term, term, term)
		}
		base += "(" + strings.Join(scores, " + ") + ") DESC, "
		if len(long) > 0 {
			base += "bm25(memories_fts, 4, 1, 2, 3), "
		}
		base += "(m.project_id IS NOT NULL) DESC, "
	}
	base += "m.updated_at DESC,m.id LIMIT ?"
	args = append(args, req.Limit)
	return base, args
}

func (a *app) projectExists(w http.ResponseWriter, r *http.Request, id string) bool {
	var exists int
	err := a.db.QueryRowContext(r.Context(), `SELECT 1 FROM projects WHERE id=?`, id).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, 404, "project not found")
		return false
	}
	if err != nil {
		writeError(w, 500, "database error")
		return false
	}
	return true
}

func quoteFTS(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// truncateRunes returns at most limit runes without splitting UTF-8 sequences.
func truncateRunes(s string, limit int) (string, bool) {
	runes := []rune(s)
	if len(runes) <= limit {
		return s, false
	}
	return string(runes[:limit]), true
}

// memoryPreview builds a bounded, safe preview for memories without a summary.
func memoryPreview(content string) string {
	preview, truncated := truncateRunes(strings.TrimSpace(content), memoryPreviewRunes)
	if truncated {
		preview += "…"
	}
	return preview
}

// memorySnippet returns a bounded window around the first matching term when
// possible, falling back to the beginning of the content.
func memorySnippet(content string, terms []string, limit int) string {
	content = strings.TrimSpace(content)
	hit := -1
	for _, term := range terms {
		if term == "" {
			continue
		}
		if i := strings.Index(content, term); i >= 0 && (hit < 0 || i < hit) {
			hit = i
		}
	}
	if hit < 0 {
		lower := strings.ToLower(content)
		for _, term := range terms {
			if term == "" {
				continue
			}
			if i := strings.Index(lower, strings.ToLower(term)); i >= 0 && (hit < 0 || i < hit) {
				hit = i
			}
		}
	}
	if hit < 0 {
		return memoryPreview(content)
	}
	if hit >= len(content) {
		// Case-folding can change byte length for rare characters.
		return memoryPreview(content)
	}
	for hit > 0 && !utf8.RuneStart(content[hit]) {
		hit--
	}
	runes := []rune(content)
	hitRune := len([]rune(content[:hit]))
	start := hitRune - limit/4
	if start < 0 {
		start = 0
	}
	end := start + limit
	if end > len(runes) {
		end = len(runes)
		start = end - limit
		if start < 0 {
			start = 0
		}
	}
	snippet := string(runes[start:end])
	if start > 0 {
		snippet = "…" + snippet
	}
	if end < len(runes) {
		snippet += "…"
	}
	return snippet
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		writeError(w, 400, "invalid JSON request")
		return false
	}
	return true
}
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, apiError{Error: msg})
}
