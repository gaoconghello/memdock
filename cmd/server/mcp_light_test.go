package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func callMCPToolResult(t *testing.T, a *app, name, args string) (map[string]json.RawMessage, error) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	if len(a.writeSecret) > 0 {
		req.Header.Set("X-MemDock-Write-Secret", string(a.writeSecret))
	}
	value, err := a.callMCPTool(req, name, json.RawMessage(args))
	if err != nil {
		return nil, err
	}
	result, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("unexpected tool result type %T", value)
	}
	structured, ok := result["structuredContent"].(json.RawMessage)
	if !ok {
		t.Fatalf("tool result missing structuredContent: %v", result)
	}
	payload := map[string]json.RawMessage{}
	if err := json.Unmarshal(structured, &payload); err != nil {
		t.Fatalf("decode structured content: %v", err)
	}
	return payload, nil
}

func TestMCPLightListSearchAndGet(t *testing.T) {
	a := newMCPTestApp(t)
	project := createManagementProject(t, a, "mcp-light")
	other := createManagementProject(t, a, "mcp-other")
	longContent := strings.Repeat("正文内容 ", 1500) + "mcp-tail-marker"

	saved, err := callMCPToolResult(t, a, "memory_save", `{"project_id":"`+project+`","title":"mcp memory","content":"`+longContent+`","summary":"MCP 概要"}`)
	if err != nil {
		t.Fatalf("memory_save: %v", err)
	}
	var id string
	if err := json.Unmarshal(saved["id"], &id); err != nil {
		t.Fatalf("saved id: %v %s", err, saved["id"])
	}

	listed, err := callMCPToolResult(t, a, "memory_list", `{"project_id":"`+project+`"}`)
	if err != nil {
		t.Fatalf("memory_list: %v", err)
	}
	var listItems []map[string]any
	if err := json.Unmarshal(listed["memories"], &listItems); err != nil {
		t.Fatalf("list memories: %v", err)
	}
	if len(listItems) != 1 {
		t.Fatalf("memory_list returned %d items", len(listItems))
	}
	item := listItems[0]
	if item["id"] != id || item["summary"] != "MCP 概要" {
		t.Fatalf("light list metadata: %v", item)
	}
	if _, ok := item["content"]; ok {
		t.Fatal("MCP memory_list exposed full content")
	}
	if _, ok := listed["next_cursor"]; ok {
		t.Fatal("single-item page should not return next_cursor")
	}

	searched, err := callMCPToolResult(t, a, "memory_search", `{"project_id":"`+project+`","query":"mcp-tail-marker"}`)
	if err != nil {
		t.Fatalf("memory_search: %v", err)
	}
	var results []map[string]any
	if err := json.Unmarshal(searched["results"], &results); err != nil {
		t.Fatalf("search results: %v", err)
	}
	if len(results) != 1 || results[0]["id"] != id {
		t.Fatalf("MCP search missed body-only tail keyword: %v", results)
	}
	if _, ok := results[0]["content"]; ok {
		t.Fatal("MCP memory_search exposed full content")
	}
	snippet, _ := results[0]["snippet"].(string)
	if !strings.Contains(snippet, "mcp-tail-marker") {
		t.Fatalf("MCP search snippet missing hit: %q", snippet)
	}

	detail, err := callMCPToolResult(t, a, "memory_get", `{"project_id":"`+project+`","id":"`+id+`"}`)
	if err != nil {
		t.Fatalf("memory_get: %v", err)
	}
	var content, summary string
	if err := json.Unmarshal(detail["content"], &content); err != nil || content != longContent {
		t.Fatalf("memory_get content = %d bytes, want %d (err=%v)", len(content), len(longContent), err)
	}
	if err := json.Unmarshal(detail["summary"], &summary); err != nil || summary != "MCP 概要" {
		t.Fatalf("memory_get summary = %q (err=%v)", summary, err)
	}

	if _, err := callMCPToolResult(t, a, "memory_get", `{"project_id":"`+other+`","id":"`+id+`"}`); err == nil {
		t.Fatal("cross-project memory_get must be rejected")
	}
	if _, err := callMCPToolResult(t, a, "memory_list", `{"project_id":"`+project+`","limit":51}`); err == nil {
		t.Fatal("memory_list limit above 50 must be rejected")
	}
	if _, err := callMCPToolResult(t, a, "memory_update", `{"project_id":"`+project+`","id":"`+id+`","summary":"`+strings.Repeat("a", maxMemorySummaryBytes+1)+`"}`); err == nil {
		t.Fatal("oversized MCP summary must be rejected")
	}
}

func TestLightListPaginationStableBeyondLegacyLimit(t *testing.T) {
	a := managementApp(t)
	project := createManagementProject(t, a, "pagination")
	for i := 0; i < 250; i++ {
		updatedAt := fmt.Sprintf("2026-03-01T00:%02d:%02dZ", i/60, i%60)
		if i < 10 {
			// Equal timestamps exercise the id tie-break.
			updatedAt = "2026-03-01T00:00:00Z"
		}
		insertTestMemory(t, a, fmt.Sprintf("page-memory-%03d", i), project, "", fmt.Sprintf("title %03d", i), "body", "", updatedAt)
	}

	expectedRows, err := a.db.Query(`SELECT id FROM memories WHERE project_id=? AND status='active' ORDER BY updated_at DESC, id DESC`, project)
	if err != nil {
		t.Fatal(err)
	}
	expected := []string{}
	for expectedRows.Next() {
		var id string
		if err := expectedRows.Scan(&id); err != nil {
			expectedRows.Close()
			t.Fatal(err)
		}
		expected = append(expected, id)
	}
	if err := expectedRows.Close(); err != nil {
		t.Fatal(err)
	}
	if len(expected) != 250 {
		t.Fatalf("expected 250 memories, got %d", len(expected))
	}

	seen := []string{}
	cursor := ""
	for page := 0; page < 10; page++ {
		args := `{"project_id":"` + project + `","limit":50`
		if cursor != "" {
			args += `,"cursor":"` + cursor + `"`
		}
		args += `}`
		response, err := callMCPToolResult(t, a, "memory_list", args)
		if err != nil {
			t.Fatalf("page %d: %v", page, err)
		}
		var items []map[string]any
		if err := json.Unmarshal(response["memories"], &items); err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			seen = append(seen, item["id"].(string))
		}
		if raw, ok := response["next_cursor"]; ok {
			if err := json.Unmarshal(raw, &cursor); err != nil {
				t.Fatal(err)
			}
			if len(items) != 50 {
				t.Fatalf("page %d returned %d items with next_cursor", page, len(items))
			}
			continue
		}
		if len(items) > 50 {
			t.Fatalf("page %d exceeded limit: %d", page, len(items))
		}
		break
	}
	if len(seen) != len(expected) {
		t.Fatalf("pagination returned %d unique slots, want %d", len(seen), len(expected))
	}
	unique := map[string]bool{}
	for _, id := range seen {
		if unique[id] {
			t.Fatalf("duplicate id across pages: %s", id)
		}
		unique[id] = true
	}
	for i := range expected {
		if seen[i] != expected[i] {
			t.Fatalf("page order mismatch at %d: got %s want %s", i, seen[i], expected[i])
		}
	}

	invalidCursor := httptest.NewRecorder()
	a.listMemories(invalidCursor, httptest.NewRequest(http.MethodGet, "/api/v1/memories?project_id="+project+"&view=light&limit=20&cursor=not-base64!", nil))
	if invalidCursor.Code != http.StatusBadRequest {
		t.Fatalf("invalid cursor status=%d body=%s", invalidCursor.Code, invalidCursor.Body)
	}
	invalidLimit := httptest.NewRecorder()
	a.listMemories(invalidLimit, httptest.NewRequest(http.MethodGet, "/api/v1/memories?project_id="+project+"&view=light&limit=0", nil))
	if invalidLimit.Code != http.StatusBadRequest {
		t.Fatalf("invalid limit status=%d body=%s", invalidLimit.Code, invalidLimit.Body)
	}
}

func mcpToolResponse(t *testing.T, a *app, name, args string) []byte {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	if len(a.writeSecret) > 0 {
		req.Header.Set("X-MemDock-Write-Secret", string(a.writeSecret))
	}
	rec := httptest.NewRecorder()
	a.mcp(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s response: %d %s", name, rec.Code, rec.Body)
	}
	return rec.Body.Bytes()
}

func TestMCPListPayloadStaysLightWithManyLongMemories(t *testing.T) {
	a := newMCPTestApp(t)
	project := createManagementProject(t, a, "payload-project")
	longBody := strings.Repeat("填充正文内容", 700) + "FULL-BODY-TAIL-MARKER"
	for i := 0; i < 30; i++ {
		summary := ""
		if i%2 == 0 {
			summary = fmt.Sprintf("第 %d 条概要", i)
		}
		insertTestMemory(t, a, fmt.Sprintf("payload-%02d", i), project, "", fmt.Sprintf("payload title %02d", i), longBody, summary, fmt.Sprintf("2026-04-01T00:%02d:00Z", i))
	}

	full := httptest.NewRecorder()
	a.listMemories(full, httptest.NewRequest(http.MethodGet, "/api/v1/memories?project_id="+project, nil))
	mcpBody := mcpToolResponse(t, a, "memory_list", `{"project_id":"`+project+`"}`)

	if strings.Contains(string(mcpBody), "FULL-BODY-TAIL-MARKER") {
		t.Fatal("MCP lightweight list leaked full body content")
	}
	if len(mcpBody) >= len(full.Body.Bytes())/2 {
		t.Fatalf("MCP lightweight list is not substantially smaller: mcp=%d full=%d", len(mcpBody), full.Body.Len())
	}
	if len(mcpBody) > 64*1024 {
		t.Fatalf("MCP lightweight list payload unexpectedly large: %d bytes", len(mcpBody))
	}
	var envelope struct {
		Result struct {
			Structured struct {
				Memories   []map[string]any `json:"memories"`
				NextCursor string           `json:"next_cursor"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(mcpBody, &envelope); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Result.Structured.Memories) != 20 || envelope.Result.Structured.NextCursor == "" {
		t.Fatalf("default page = %d items, next_cursor=%q", len(envelope.Result.Structured.Memories), envelope.Result.Structured.NextCursor)
	}
	t.Logf("30 long memories (~%d bytes each): HTTP full list default=%d bytes; MCP memory_list response (default 20, text+structuredContent)=%d bytes",
		len(longBody), full.Body.Len(), len(mcpBody))
}

func TestMCPListFullLastPage(t *testing.T) {
	a := newMCPTestApp(t)
	project := createManagementProject(t, a, "full-page")
	args := `{"project_id":"` + project + `","project_only":true,"limit":50}`
	for i := 0; i < 51; i++ {
		insertTestMemory(t, a, fmt.Sprintf("row-%02d", i), project, "", "Title", "Body", "Summary", "2026-04-01T00:00:00Z")
		if i < 49 {
			continue
		}
		page, err := callMCPToolResult(t, a, "memory_list", args)
		if err != nil {
			t.Fatal(err)
		}
		var items []json.RawMessage
		if err := json.Unmarshal(page["memories"], &items); err != nil {
			t.Fatal(err)
		}
		if len(items) != 50 {
			t.Fatal("expected 50 rows")
		}
		if _, more := page["next_cursor"]; more != (i == 50) {
			t.Fatalf("rows=%d, next_cursor present=%v", i+1, more)
		}
	}
}
