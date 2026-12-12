package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestDirectReadScopes(t *testing.T) {
	a := newMCPTestApp(t)
	project := createManagementProject(t, a, "Pulse")
	other := createManagementProject(t, a, "Other")
	ops := createSharedKnowledgeBase(t, a, "运维")
	docs := createSharedKnowledgeBase(t, a, "文档")
	if _, err := a.db.Exec(`UPDATE projects SET aliases='["语音房"]' WHERE id=?`, project); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec("INSERT INTO repositories VALUES('example.org/org/pulse',?)", project); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ id, project, kb string }{{"local", project, ""}, {"foreign", other, ""}, {"ops", "", ops}, {"docs", "", docs}} {
		insertTestMemory(t, a, item.id, item.project, item.kb, "OpenClaw", "body-"+item.id, "", "2026")
	}
	for _, tc := range []struct{ scope, want string }{
		{`"project_name":"pulse"`, "local ops docs"},
		{`"project_name":"语音房","project_only":true`, "local"},
		{`"repository":"https://example.org/org/pulse.git"`, "local ops docs"},
		{`"repository":"git@example.org:org/pulse.git","project_id":"` + project + `","project_only":true`, "local"},
		{`"knowledge_base_name":"运维"`, "ops"},
		{`"knowledge_base_name":"文档","project_name":"Pulse"`, "docs"},
		{`"scope":"shared"`, "ops docs"},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			want := strings.Fields(tc.want)
			for _, tool := range []string{"memory_search", "memory_list"} {
				key, extra := "memories", ""
				if tool == "memory_search" {
					key, extra = "results", `,"query":"openclaw"`
				}
				r, err := callMCPToolResult(t, a, tool, "{"+tc.scope+extra+"}")
				if err != nil {
					t.Fatal(err)
				}
				var rows []searchResult
				if err := json.Unmarshal(r[key], &rows); err != nil || len(rows) != len(want) {
					t.Fatalf("%s: %s %v", tool, r, err)
				}
				for _, row := range rows {
					if !strings.Contains(" "+tc.want+" ", " "+row.ID+" ") {
						t.Fatalf("%s leaked %s", tool, row.ID)
					}
				}
			}
			for _, id := range []string{"local", "foreign", "ops", "docs"} {
				r, err := callMCPToolResult(t, a, "memory_get", fmt.Sprintf(`{%s,"id":"%s"}`, tc.scope, id))
				if strings.Contains(tc.want, id) {
					if err != nil || string(r["content"]) != `"body-`+id+`"` {
						t.Fatalf("%s: %v %s", id, err, r)
					}
				} else if err == nil || !strings.Contains(err.Error(), "404") {
					t.Errorf("out of scope %s: %v", id, err)
				}
			}
		})
	}
	for _, raw := range []string{`"scope":"shared"`, `"project_name":"Pulse"`, `"repository":"https://example.org/org/pulse.git"`, `"knowledge_base_name":"运维"`} {
		if _, err := callMCPToolResult(t, a, "memory_save", `{"project_id":"`+project+`","title":"t","content":"c",`+raw+`}`); err == nil {
			t.Error("write accepted a read selector", raw)
		}
	}
}

func TestReadScopeErrorsAndCandidates(t *testing.T) {
	a := newMCPTestApp(t)
	p := createManagementProject(t, a, "demo")
	other := createManagementProject(t, a, "other")
	if _, err := a.db.Exec(`UPDATE projects SET aliases='["Demo"]' WHERE id=?`, other); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec("INSERT INTO repositories VALUES('host/app',?)", other); err != nil {
		t.Fatal(err)
	}
	createSharedKnowledgeBase(t, a, "ops")
	createSharedKnowledgeBase(t, a, "OPS")
	for _, tc := range []struct {
		raw        string
		status     int
		code, hint string
	}{
		{`{"query":"x"}`, 400, "SCOPE_REQUIRED", "project_list"},
		{`{"scope":"shared"}`, 400, "QUERY_REQUIRED", "memory_list"},
		{`{"query":"x","project_id":"demo"}`, 404, "PROJECT_NOT_FOUND", "project_name"},
		{`{"query":"x","project_name":"demo"}`, 409, "AMBIGUOUS_PROJECT", "project_id"},
		{`{"query":"x","knowledge_base_name":"ops"}`, 409, "AMBIGUOUS_LIBRARY", "knowledge_base_id"},
		{`{"query":"x","knowledge_base_name":"unknown"}`, 404, "LIBRARY_NOT_FOUND", "knowledge_base_list"},
		{`{"query":"x","repository":"https://host/app","project_id":"` + p + `"}`, 404, "REPOSITORY_NOT_BOUND", "project_lookup"},
		{`{"query":"x","repository":"D:/local"}`, 400, "INVALID_REPOSITORY", "HTTPS"},
		{`{"query":"x","scope":"shared","project_id":"` + p + `"}`, 400, "SCOPE_CONFLICT", "shared"},
		{`{"query":"x","scope":"shared","project_only":true}`, 400, "SCOPE_CONFLICT", "shared"},
		{`{"query":"x","scope":"shared","knowledge_base_name":"ops"}`, 400, "SCOPE_CONFLICT", "shared"},
		{`{"query":"x","scope":"all"}`, 400, "SCOPE_CONFLICT", "shared"},
		{`{"query":"x","project_name":"demo","project_id":"` + p + `"}`, 400, "SCOPE_CONFLICT", "project"},
	} {
		w := callManagement(t, a, "POST", "/api/v1/memories/search", tc.raw, a.searchMemories, false)
		var body struct {
			Code, Hint, Error string
			Candidates        []namedTarget
		}
		if json.Unmarshal(w.Body.Bytes(), &body) != nil || w.Code != tc.status || body.Code != tc.code || !strings.Contains(body.Hint, tc.hint) || body.Error == "" {
			t.Errorf("%s returned %d %s", tc.raw, w.Code, w.Body.String())
		}
		if tc.status == 409 && (len(body.Candidates) != 2 || body.Candidates[0].ID == body.Candidates[1].ID) {
			t.Errorf("missing candidates: %s", w.Body)
		}
		if _, err := callMCPToolResult(t, a, "memory_search", tc.raw); err == nil || !strings.Contains(err.Error(), tc.hint) {
			t.Errorf("MCP %s: %v", tc.raw, err)
		}
	}
}
