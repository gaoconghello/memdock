package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func newMCPTestApp(t *testing.T) *app {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "mcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if err := migrate(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	return &app{db: db, writeSecret: []byte(strings.Repeat("k", 32))}
}

func TestSecureMCPProjectCreateAndSaveWithUnifiedSecret(t *testing.T) {
	a := newMCPTestApp(t)
	a.mode = "secure"
	a.writeSecret = []byte(strings.Repeat("s", 32))
	call := func(name, args string) (map[string]json.RawMessage, bool) {
		t.Helper()
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`
		req := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
		req.Header.Set("Accept", "application/json")
		req.Header.Set("X-MemDock-Write-Secret", string(a.writeSecret))
		req.TLS = &tlsState
		rec := httptest.NewRecorder()
		a.authenticate(http.HandlerFunc(a.mcp)).ServeHTTP(rec, req)
		var response struct {
			Result struct {
				Structured map[string]json.RawMessage `json:"structuredContent"`
				IsError    bool                       `json:"isError"`
			} `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		return response.Result.Structured, response.Result.IsError
	}
	project, failed := call("project_resolve", `{"name":"raspberry-pi-gateway"}`)
	var id string
	if failed || json.Unmarshal(project["project_id"], &id) != nil || !strings.HasPrefix(id, "prj_") {
		t.Fatalf("create project: %s", project)
	}
	_, failed = call("memory_save", `{"project_id":"`+id+`","title":"test","content":"saved"}`)
	if failed {
		t.Fatal("save failed")
	}
	_, err := a.db.Exec(`INSERT INTO knowledge_bases(id,name,created_at) VALUES('kb_shared','shared','2026-01-01')`)
	if err != nil {
		t.Fatal(err)
	}
	libraries, failed := call("knowledge_base_list", `{}`)
	var items []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if failed || json.Unmarshal(libraries["knowledge_bases"], &items) != nil || len(items) != 1 || items[0].Name != "shared" || items[0].ID != "kb_shared" {
		t.Fatalf("list shared libraries: %v", libraries)
	}
	_, failed = call("memory_save", `{"project_id":"`+id+`","knowledge_base_id":"`+items[0].ID+`","title":"test","content":"saved"}`)
	if failed {
		t.Fatal("shared save failed")
	}
	var sharedCount int
	if err := a.db.QueryRow(`SELECT count(*) FROM memories WHERE knowledge_base_id='kb_shared' AND project_id IS NULL AND title='test'`).Scan(&sharedCount); err != nil || sharedCount != 1 {
		t.Fatalf("shared memory count %d: %v", sharedCount, err)
	}
	var count int
	if err := a.db.QueryRow(`SELECT count(*) FROM memories WHERE title='test' AND project_id=? AND knowledge_base_id IS NULL`, id).Scan(&count); err != nil || count != 1 {
		t.Fatalf("memory count %d: %v", count, err)
	}
	search, failed := call("memory_search", `{"project_id":"`+id+`","query":"saved"}`)
	if failed || !strings.Contains(string(search["results"]), "saved") {
		t.Fatalf("authenticated MCP search failed: %s", search)
	}
	_, failed = call("project_resolve", `{"project_id":"missing","name":"new"}`)
	if !failed {
		t.Fatal("unknown existing project ID must be rejected")
	}
}

func TestMCPOverHTTP(t *testing.T) {
	a := newMCPTestApp(t)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /mcp", a.mcp)
	server := httptest.NewServer(mux)
	defer server.Close()
	request, err := http.NewRequest(http.MethodPost, server.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":"http-init","method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"http-test","version":"1"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || response.Header.Get("MCP-Protocol-Version") != mcpProtocolVersion || !strings.Contains(string(body), `"serverInfo":{"name":"memdock","version":"0.1"}`) {
		t.Fatalf("HTTP MCP initialize: status=%d headers=%v body=%s", response.StatusCode, response.Header, body)
	}
}

func TestWebIndexAndStatus(t *testing.T) {
	a := newMCPTestApp(t)
	web := httptest.NewRecorder()
	a.webIndex(web, httptest.NewRequest(http.MethodGet, "/", nil))
	if web.Code != 200 || !strings.Contains(web.Body.String(), "MemDock") {
		t.Fatalf("web index: %d", web.Code)
	}
	status := httptest.NewRecorder()
	a.systemStatus(status, httptest.NewRequest(http.MethodGet, "/api/v1/status", nil))
	if status.Code != 200 || !strings.Contains(status.Body.String(), `"database":"ok"`) || !strings.Contains(status.Body.String(), `"mode":"private"`) {
		t.Fatalf("status: %d %s", status.Code, status.Body)
	}
}

func TestMCPReadInstructionsAndSchema(t *testing.T) {
	a := newMCPTestApp(t)
	req := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
	req.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	a.mcp(w, req)
	var reply struct{ Result struct{ Instructions string } }
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"project_lookup", "knowledge_base_list", "memory_search", "memory_get", "project_only", "knowledge_base_id"} {
		if !strings.Contains(reply.Result.Instructions, word) {
			t.Errorf("initialize lacks %s", word)
		}
	}
	count := 0
	for _, tool := range mcpTools() {
		switch tool["name"] {
		case "memory_search", "memory_list", "memory_get":
			count++
			schema := tool["inputSchema"].(map[string]any)
			fields := schema["properties"].(map[string]any)
			if fields["knowledge_base_id"] == nil || fields["project_id"] == nil || fields["project_only"] == nil || schema["anyOf"] == nil {
				t.Fatalf("missing scope in %v", tool)
			}
			for _, field := range readScopeKeys {
				if fields[field] == nil {
					t.Errorf("%v missing %s", tool["name"], field)
				}
			}
			for _, key := range schema["required"].([]string) {
				if key == "project_id" {
					t.Fatal("library-only calls blocked")
				}
			}
		}
	}
	if count != 3 {
		t.Fatal(count)
	}
}

func TestMCPStandaloneLibraryScope(t *testing.T) {
	a := newMCPTestApp(t)
	p := createManagementProject(t, a, "local")
	kb := createSharedKnowledgeBase(t, a, "ops")
	other := createSharedKnowledgeBase(t, a, "other")
	insertTestMemory(t, a, "local", p, "", "openclaw", "local-only", "", "2026")
	insertTestMemory(t, a, "in-scope", "", kb, "openclaw", "expected", "", "2026")
	insertTestMemory(t, a, "outside", "", other, "openclaw", "other-only", "", "2026")
	for _, tc := range []struct{ tool, args, key string }{
		{"memory_search", `"query":"openclaw",`, "results"},
		{"memory_list", "", "memories"},
		{"memory_get", `"id":"in-scope",`, "content"},
	} {
		for _, extra := range []string{"", `"project_id":"` + p + `",`} {
			r, err := callMCPToolResult(t, a, tc.tool, "{"+tc.args+extra+`"knowledge_base_id":"`+kb+`"}`)
			if err != nil {
				t.Fatal(err)
			}
			if tc.key == "content" {
				if string(r[tc.key]) != `"expected"` {
					t.Fatal(r)
				}
			} else {
				var items []searchResult
				if json.Unmarshal(r[tc.key], &items) != nil || len(items) != 1 || items[0].ID != "in-scope" {
					t.Fatalf("%s: %s", tc.tool, r)
				}
			}
		}
		for _, scope := range []string{`"project_id":""`, `"knowledge_base_id":"bad"`, `"project_id":"bad","knowledge_base_id":"` + kb + `"`, `"project_only":true,"knowledge_base_id":"` + kb + `"`} {
			if _, err := callMCPToolResult(t, a, tc.tool, "{"+tc.args+scope+"}"); err == nil {
				t.Errorf("%s accepted %s", tc.tool, scope)
			}
		}
	}
	for _, id := range []string{"outside", "local"} {
		if _, err := callMCPToolResult(t, a, "memory_get", `{"knowledge_base_id":"`+kb+`","id":"`+id+`"}`); err == nil || !strings.Contains(err.Error(), "404") {
			t.Errorf("read %s: %v", id, err)
		}
	}
	if _, err := callMCPToolResult(t, a, "memory_get", `{"project_id":"`+p+`","project_only":true,"id":"in-scope"}`); err == nil {
		t.Fatal("project-only read leaked shared content")
	}
	saved, err := callMCPToolResult(t, a, "memory_save", `{"knowledge_base_id":"`+kb+`","title":"x","content":"y"}`)
	if err != nil || string(saved["knowledge_base_id"]) != `"`+kb+`"` || string(saved["project_id"]) != `""` {
		t.Fatalf("explicit shared library: %s %v", saved, err)
	}
}

func TestMCPSharedSaveWithoutProject(t *testing.T) {
	a := newMCPTestApp(t)
	kb := createSharedKnowledgeBase(t, a, "经验")
	for _, target := range []string{`"scope":"shared"`, `"knowledge_base_id":"` + kb + `"`} {
		saved, err := callMCPToolResult(t, a, "memory_save", `{`+target+`,"title":"x","content":"shared body"}`)
		if err != nil || string(saved["knowledge_base_id"]) != `"`+kb+`"` || string(saved["project_id"]) != `""` {
			t.Fatalf("%s: %s %v", target, saved, err)
		}
		got, err := callMCPToolResult(t, a, "memory_get", `{"scope":"shared","id":`+string(saved["id"])+`}`)
		if err != nil || string(got["content"]) != `"shared body"` {
			t.Fatalf("read saved memory: %s %v", got, err)
		}
	}
	var projects, shared int
	err := a.db.QueryRow(`SELECT (SELECT count(*) FROM projects), count(*) FROM memories WHERE project_id IS NULL AND knowledge_base_id=?`, kb).Scan(&projects, &shared)
	if err != nil || projects != 0 || shared != 2 {
		t.Fatalf("projects=%d shared=%d err=%v", projects, shared, err)
	}
}

func TestMCPSharedSaveSchema(t *testing.T) {
	for _, tool := range mcpTools() {
		if tool["name"] != "memory_save" {
			continue
		}
		schema := tool["inputSchema"].(map[string]any)
		fields := schema["properties"].(map[string]any)
		if strings.Join(schema["required"].([]string), ",") != "title,content" {
			t.Fatalf("unexpected required fields: %v", schema["required"])
		}
		targets := map[string]bool{}
		for _, choice := range schema["anyOf"].([]map[string]any) {
			targets[strings.Join(choice["required"].([]string), ",")] = true
		}
		for _, key := range []string{"scope", "knowledge_base_id", "project_id"} {
			if fields[key] == nil || !targets[key] {
				t.Errorf("missing save target %s", key)
			}
		}
		return
	}
	t.Fatal("missing memory_save")
}
