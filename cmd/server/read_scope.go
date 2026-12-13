package main

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

type readScope struct {
	ProjectID         string `json:"project_id,omitempty"`
	ProjectName       string `json:"project_name,omitempty"`
	Repository        string `json:"repository,omitempty"`
	KnowledgeBaseID   string `json:"knowledge_base_id,omitempty"`
	KnowledgeBaseName string `json:"knowledge_base_name,omitempty"`
	ProjectOnly       bool   `json:"project_only,omitempty"`
	Scope             string `json:"scope,omitempty"`
}

func readScopeFromQuery(q url.Values) readScope {
	return readScope{ProjectID: q.Get("project_id"), ProjectName: q.Get("project_name"), Repository: q.Get("repository"),
		KnowledgeBaseID: q.Get("knowledge_base_id"), KnowledgeBaseName: q.Get("knowledge_base_name"), ProjectOnly: q.Get("project_only") == "true", Scope: q.Get("scope")}
}

const missingReadScope = "Use repository for Git, or the directory binding (project_id) or non-Git folder basename (project_name). For a named library use knowledge_base_id or knowledge_base_name. Ask the user on ambiguity. Never iterate over project_list."

func writeAPIHint(w http.ResponseWriter, status int, code, msg, hint string) {
	writeJSON(w, status, map[string]string{"error": msg, "code": code, "hint": hint})
}

func repositoryConflict(w http.ResponseWriter, msg string) {
	writeAPIHint(w, 409, "REPOSITORY_CONFLICT", msg, "Check the remote with project_lookup and existing bindings with project_info. Ask the user before changing a binding.")
}

func projectNotFound(w http.ResponseWriter) {
	writeAPIHint(w, 404, "PROJECT_NOT_FOUND", "project not found", "Verify project_id with project_lookup. For a name use project_name. If the directory is unmatched ask the user, never try other projects.")
}

func libraryNotFound(w http.ResponseWriter) {
	writeAPIHint(w, 404, "LIBRARY_NOT_FOUND", "shared knowledge base not found", "Use knowledge_base_list to verify the library name or ID. Do not search other libraries.")
}

type namedTarget struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Exact matches only. A name collision, including an alias, requires user selection.
func (a *app) findNamedTarget(w http.ResponseWriter, r *http.Request, name string, library bool) (namedTarget, bool) {
	query := `SELECT id,name FROM projects WHERE name=?1 COLLATE NOCASE OR EXISTS(SELECT 1 FROM json_each(projects.aliases) WHERE value=?1 COLLATE NOCASE) ORDER BY name,id`
	if library {
		query = `SELECT id,name FROM knowledge_bases WHERE name=? COLLATE NOCASE ORDER BY name,id`
	}
	rows, err := a.db.QueryContext(r.Context(), query, strings.TrimSpace(name))
	if err != nil {
		writeError(w, 500, "database error")
		return namedTarget{}, false
	}
	defer rows.Close()
	var matches []namedTarget
	for rows.Next() {
		var item namedTarget
		if err := rows.Scan(&item.ID, &item.Name); err != nil {
			writeError(w, 500, "database error")
			return namedTarget{}, false
		}
		matches = append(matches, item)
	}
	if rows.Err() != nil {
		writeError(w, 500, "database error")
		return namedTarget{}, false
	}
	switch len(matches) {
	case 0:
		if library {
			libraryNotFound(w)
		} else {
			projectNotFound(w)
		}
	case 1:
		return matches[0], true
	default:
		code, msg, key := "AMBIGUOUS_PROJECT", "ambiguous project name or alias", "project_id"
		if library {
			code, msg, key = "AMBIGUOUS_LIBRARY", "ambiguous shared library name", "knowledge_base_id"
		}
		writeJSON(w, 409, map[string]any{"error": msg, "code": code, "hint": "Ask the user to choose a candidate and retry with " + key + ".", "candidates": matches})
	}
	return namedTarget{}, false
}

type projectMatch struct {
	ID         string `json:"project_id"`
	Name       string `json:"name"`
	Repository string `json:"repository"`
}

// Lookup and memory reads use exactly the same bindings. Never create a project here.
func (a *app) findProject(w http.ResponseWriter, r *http.Request, req resolveRequest) (projectMatch, bool) {
	var p projectMatch
	if req.Name != "" {
		if req.ProjectID != "" || req.Repository != "" {
			writeAPIHint(w, 400, "SCOPE_CONFLICT", "use name alone", "Choose a project name or verify a repository with its bound project_id.")
			return p, false
		}
		match, ok := a.findNamedTarget(w, r, req.Name, false)
		return projectMatch{ID: match.ID, Name: match.Name}, ok
	}
	repo, err := normalizeRepository(req.Repository)
	if err != nil || (req.Repository != "" && repo == "") {
		writeAPIHint(w, 400, "INVALID_REPOSITORY", "invalid repository", "Supply a credential-free HTTPS, SSH or SCP Git remote, not a local path.")
		return p, false
	}
	p.Repository = repo
	switch {
	case repo != "":
		err = a.db.QueryRowContext(r.Context(), `SELECT p.id,p.name FROM projects p JOIN repositories x ON x.project_id=p.id WHERE x.canonical=?`, repo).Scan(&p.ID, &p.Name)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && req.ProjectID != "" && p.ID != req.ProjectID) {
			writeAPIHint(w, 404, "REPOSITORY_NOT_BOUND", "repository is not bound to selected project", "Check each remote using project_lookup(repository) alone. A supplied project_id can also cause this mismatch. Never create or bind during recall.")
			return p, false
		}
	case req.ProjectID != "":
		p.ID = req.ProjectID
		err = a.db.QueryRowContext(r.Context(), `SELECT name FROM projects WHERE id=?`, p.ID).Scan(&p.Name)
		if errors.Is(err, sql.ErrNoRows) {
			projectNotFound(w)
			return p, false
		}
	default:
		writeAPIHint(w, 400, "PROJECT_REQUIRED", "repository, name or project_id is required", "Use project_list and ask the user if the checkout has no binding.")
		return p, false
	}
	if err != nil {
		writeError(w, 500, "database error")
		return p, false
	}
	return p, true
}

func (a *app) resolveReadScope(w http.ResponseWriter, r *http.Request, s *readScope) bool {
	project := s.ProjectID != "" || s.ProjectName != "" || s.Repository != ""
	library := s.KnowledgeBaseID != "" || s.KnowledgeBaseName != ""
	if s.Scope != "" {
		if s.Scope != "shared" || project || library || s.ProjectOnly {
			writeAPIHint(w, 400, "SCOPE_CONFLICT", "invalid or conflicting scope", "Use scope=shared alone for all shared libraries, or omit scope and specify a project or library.")
			return false
		}
		return true
	}
	if !project && !library {
		writeAPIHint(w, 400, "SCOPE_REQUIRED", "search scope is required", missingReadScope)
		return false
	}
	if (library && s.ProjectOnly) || (s.KnowledgeBaseID != "" && s.KnowledgeBaseName != "") {
		writeAPIHint(w, 400, "SCOPE_CONFLICT", "conflicting library selection", "Use one library ID or name without project_only.")
		return false
	}
	if project {
		p, ok := a.findProject(w, r, resolveRequest{ProjectID: s.ProjectID, Name: s.ProjectName, Repository: s.Repository})
		if !ok {
			return false
		}
		s.ProjectID = p.ID
	}
	if s.KnowledgeBaseName != "" {
		kb, ok := a.findNamedTarget(w, r, s.KnowledgeBaseName, true)
		if !ok {
			return false
		}
		s.KnowledgeBaseID = kb.ID
	} else if s.KnowledgeBaseID != "" {
		return a.sharedKnowledgeBaseExists(w, r, s.KnowledgeBaseID)
	}
	return true
}

// Apply the resolved scope in the statement returning the data, including body reads.
func (s readScope) filter() (string, []any) {
	switch {
	case s.Scope == "shared":
		return "m.knowledge_base_id IS NOT NULL", nil
	case s.KnowledgeBaseID != "":
		return "m.knowledge_base_id=?", []any{s.KnowledgeBaseID}
	case s.ProjectOnly:
		return "m.project_id=?", []any{s.ProjectID}
	default:
		return "(m.project_id=? OR m.knowledge_base_id IS NOT NULL)", []any{s.ProjectID}
	}
}
