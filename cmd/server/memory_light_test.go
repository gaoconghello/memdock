package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func insertTestMemory(t *testing.T, a *app, id, projectID, kbID, title, content, summary, updatedAt string) {
	t.Helper()
	var projectValue, kbValue any
	if projectID != "" {
		projectValue = projectID
	} else {
		kbValue = kbID
	}
	if _, err := a.db.Exec(`INSERT INTO memories(id,project_id,knowledge_base_id,title,content,summary,category,created_at,updated_at) VALUES(?,?,?,?,?,?,'','2026-01-01',?)`, id, projectValue, kbValue, title, content, summary, updatedAt); err != nil {
		t.Fatal(err)
	}
}

func decodeMemoryBody(t *testing.T, body []byte) []map[string]any {
	t.Helper()
	var response struct {
		Memories []map[string]any `json:"memories"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatalf("decode memories: %v body=%s", err, body)
	}
	return response.Memories
}

func findMemoryItem(t *testing.T, items []map[string]any, id string) map[string]any {
	t.Helper()
	for _, item := range items {
		if item["id"] == id {
			return item
		}
	}
	t.Fatalf("memory %q not in response: %v", id, items)
	return nil
}

func TestMemorySummaryWriteUpdateAndClear(t *testing.T) {
	a := managementApp(t)
	project := createManagementProject(t, a, "summary-project")

	created := callManagement(t, a, http.MethodPost, "/api/v1/memories",
		`{"project_id":"`+project+`","title":"title","content":"body","summary":"first summary"}`, a.createMemory, true)
	if created.Code != http.StatusCreated {
		t.Fatalf("create with summary: %d %s", created.Code, created.Body)
	}
	var createdResponse struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &createdResponse); err != nil {
		t.Fatal(err)
	}
	id := createdResponse.ID
	var summary string
	if err := a.db.QueryRow(`SELECT summary FROM memories WHERE id=?`, id).Scan(&summary); err != nil || summary != "first summary" {
		t.Fatalf("stored summary = %q, err=%v", summary, err)
	}

	unauthorized := callManagement(t, a, http.MethodPatch, "/api/v1/memories/"+id,
		`{"project_id":"`+project+`","summary":"should not persist"}`, a.updateMemory, false)
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("summary write without secret status=%d body=%s", unauthorized.Code, unauthorized.Body)
	}

	titleOnly := callManagement(t, a, http.MethodPatch, "/api/v1/memories/"+id,
		`{"project_id":"`+project+`","title":"new title"}`, a.updateMemory, true)
	if titleOnly.Code != http.StatusOK {
		t.Fatalf("title-only update: %d %s", titleOnly.Code, titleOnly.Body)
	}
	if err := a.db.QueryRow(`SELECT summary FROM memories WHERE id=?`, id).Scan(&summary); err != nil || summary != "first summary" {
		t.Fatalf("summary should survive a title-only update: %q err=%v", summary, err)
	}

	contentOnly := callManagement(t, a, http.MethodPatch, "/api/v1/memories/"+id,
		`{"project_id":"`+project+`","content":"replacement body"}`, a.updateMemory, true)
	if contentOnly.Code != http.StatusOK {
		t.Fatalf("content-only update: %d %s", contentOnly.Code, contentOnly.Body)
	}
	if err := a.db.QueryRow(`SELECT summary FROM memories WHERE id=?`, id).Scan(&summary); err != nil || summary != "" {
		t.Fatalf("content-only update must clear summary: %q err=%v", summary, err)
	}

	setSummary := callManagement(t, a, http.MethodPatch, "/api/v1/memories/"+id,
		`{"project_id":"`+project+`","summary":"second summary"}`, a.updateMemory, true)
	if setSummary.Code != http.StatusOK {
		t.Fatalf("summary-only update: %d %s", setSummary.Code, setSummary.Body)
	}
	if err := a.db.QueryRow(`SELECT summary FROM memories WHERE id=?`, id).Scan(&summary); err != nil || summary != "second summary" {
		t.Fatalf("summary-only update = %q, err=%v", summary, err)
	}

	contentWithSummary := callManagement(t, a, http.MethodPatch, "/api/v1/memories/"+id,
		`{"project_id":"`+project+`","content":"third body","summary":"third summary"}`, a.updateMemory, true)
	if contentWithSummary.Code != http.StatusOK {
		t.Fatalf("content+summary update: %d %s", contentWithSummary.Code, contentWithSummary.Body)
	}
	if err := a.db.QueryRow(`SELECT summary FROM memories WHERE id=?`, id).Scan(&summary); err != nil || summary != "third summary" {
		t.Fatalf("content+summary update = %q, err=%v", summary, err)
	}

	cleared := callManagement(t, a, http.MethodPatch, "/api/v1/memories/"+id,
		`{"project_id":"`+project+`","summary":""}`, a.updateMemory, true)
	if cleared.Code != http.StatusOK {
		t.Fatalf("clear summary: %d %s", cleared.Code, cleared.Body)
	}
	if err := a.db.QueryRow(`SELECT summary FROM memories WHERE id=?`, id).Scan(&summary); err != nil || summary != "" {
		t.Fatalf("explicit empty summary must clear it: %q err=%v", summary, err)
	}

	tooLong := strings.Repeat("a", maxMemorySummaryBytes+1)
	rejectedCreate := callManagement(t, a, http.MethodPost, "/api/v1/memories",
		`{"project_id":"`+project+`","title":"t","content":"c","summary":"`+tooLong+`"}`, a.createMemory, true)
	if rejectedCreate.Code != http.StatusBadRequest {
		t.Fatalf("oversized create summary status=%d body=%s", rejectedCreate.Code, rejectedCreate.Body)
	}
	rejectedUpdate := callManagement(t, a, http.MethodPatch, "/api/v1/memories/"+id,
		`{"project_id":"`+project+`","summary":"`+tooLong+`"}`, a.updateMemory, true)
	if rejectedUpdate.Code != http.StatusBadRequest {
		t.Fatalf("oversized update summary status=%d body=%s", rejectedUpdate.Code, rejectedUpdate.Body)
	}

	get := callManagement(t, a, http.MethodGet, "/api/v1/memories/"+id+"?project_id="+project, "", a.getMemory, false)
	if get.Code != http.StatusOK {
		t.Fatalf("detail response: %d %s", get.Code, get.Body)
	}
	var detail map[string]any
	if err := json.Unmarshal(get.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if content, _ := detail["content"].(string); content != "third body" {
		t.Fatalf("detail content = %q", content)
	}
}

func TestLightListSummaryAndLegacyPreview(t *testing.T) {
	a := managementApp(t)
	project := createManagementProject(t, a, "light-list")
	longContent := strings.Repeat("旧记录正文", 300)
	insertTestMemory(t, a, "old-memory", project, "", "old title", longContent, "", "2026-02-01T00:00:00Z")
	insertTestMemory(t, a, "summary-memory", project, "", "new title", longContent+" by summary", "一句话概要", "2026-02-02T00:00:00Z")

	rec := httptest.NewRecorder()
	a.listMemories(rec, httptest.NewRequest(http.MethodGet, "/api/v1/memories?project_id="+project+"&view=light", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("light list: %d %s", rec.Code, rec.Body)
	}
	items := decodeMemoryBody(t, rec.Body.Bytes())
	if len(items) != 2 {
		t.Fatalf("light list returned %d items", len(items))
	}
	oldItem := findMemoryItem(t, items, "old-memory")
	if _, ok := oldItem["content"]; ok {
		t.Fatal("light list exposed full content")
	}
	oldSummary, _ := oldItem["summary"].(string)
	if oldSummary != "" {
		t.Fatalf("legacy memory summary = %q, want empty", oldSummary)
	}
	excerpt, _ := oldItem["excerpt"].(string)
	if excerpt == "" || strings.Contains(excerpt, longContent) {
		t.Fatalf("legacy memory excerpt missing or unbounded: %d runes", len([]rune(excerpt)))
	}
	if runes := len([]rune(excerpt)); runes > memoryPreviewRunes+1 {
		t.Fatalf("legacy excerpt has %d runes, limit %d", runes, memoryPreviewRunes)
	}
	if !strings.HasSuffix(excerpt, "…") {
		t.Fatalf("truncated excerpt should be marked: %q", excerpt)
	}
	newItem := findMemoryItem(t, items, "summary-memory")
	if summary, _ := newItem["summary"].(string); summary != "一句话概要" {
		t.Fatalf("light list summary = %q", summary)
	}
	if _, ok := newItem["excerpt"]; ok {
		t.Fatal("excerpt should only be returned when summary is empty")
	}
	if _, ok := newItem["content"]; ok {
		t.Fatal("light list exposed full content for summarized memory")
	}
	if source, _ := newItem["knowledge_base_type"].(string); source != "project" {
		t.Fatalf("light list source = %q", source)
	}

	full := httptest.NewRecorder()
	a.listMemories(full, httptest.NewRequest(http.MethodGet, "/api/v1/memories?project_id="+project, nil))
	if full.Code != http.StatusOK {
		t.Fatalf("default list: %d %s", full.Code, full.Body)
	}
	fullItems := decodeMemoryBody(t, full.Body.Bytes())
	for _, item := range fullItems {
		if content, _ := item["content"].(string); content != longContent && content != longContent+" by summary" {
			t.Fatalf("default HTTP list no longer returns full content: %v", item)
		}
		if _, ok := item["summary"]; !ok {
			t.Fatal("default HTTP list missing summary field")
		}
	}
}

func TestLightSearchKeepsBodyMatchingAndBoundsPayload(t *testing.T) {
	a := managementApp(t)
	project := createManagementProject(t, a, "light-search")
	longContent := strings.Repeat("前文填充内容 ", 2000) + "tail-keyword-marker"
	insertTestMemory(t, a, "long-memory", project, "", "long title", longContent, "概要只描述开头", "2026-02-01T00:00:00Z")

	light := httptest.NewRecorder()
	a.searchMemories(light, httptest.NewRequest(http.MethodPost, "/api/v1/memories/search",
		strings.NewReader(`{"project_id":"`+project+`","query":"tail-keyword-marker","view":"light"}`)))
	if light.Code != http.StatusOK {
		t.Fatalf("light search: %d %s", light.Code, light.Body)
	}
	var lightResponse struct {
		Results []struct {
			ID      string `json:"id"`
			Summary string `json:"summary"`
			Snippet string `json:"snippet"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := json.Unmarshal(light.Body.Bytes(), &lightResponse); err != nil {
		t.Fatal(err)
	}
	if len(lightResponse.Results) != 1 || lightResponse.Results[0].ID != "long-memory" {
		t.Fatalf("tail keyword not found: %s", light.Body)
	}
	result := lightResponse.Results[0]
	if result.Content != "" {
		t.Fatal("light search exposed full content")
	}
	if result.Summary != "概要只描述开头" {
		t.Fatalf("light search summary = %q", result.Summary)
	}
	if !strings.Contains(result.Snippet, "tail-keyword-marker") {
		t.Fatalf("light search snippet should include the match: %q", result.Snippet)
	}
	if runes := len([]rune(result.Snippet)); runes > memoryPreviewRunes+2 {
		t.Fatalf("snippet has %d runes, limit %d", runes, memoryPreviewRunes)
	}

	full := httptest.NewRecorder()
	a.searchMemories(full, httptest.NewRequest(http.MethodPost, "/api/v1/memories/search",
		strings.NewReader(`{"project_id":"`+project+`","query":"tail-keyword-marker"}`)))
	if full.Code != http.StatusOK || !strings.Contains(full.Body.String(), `"id":"long-memory"`) {
		t.Fatalf("default search lost body matching: %d %s", full.Code, full.Body)
	}

	fullList := httptest.NewRecorder()
	a.listMemories(fullList, httptest.NewRequest(http.MethodGet, "/api/v1/memories?project_id="+project, nil))
	lightList := httptest.NewRecorder()
	a.listMemories(lightList, httptest.NewRequest(http.MethodGet, "/api/v1/memories?project_id="+project+"&view=light", nil))
	if fullList.Body.Len() <= lightList.Body.Len() {
		t.Fatalf("light list is not smaller: full=%d light=%d", fullList.Body.Len(), lightList.Body.Len())
	}
	if lightList.Body.Len() > 2048 {
		t.Fatalf("light list payload unexpectedly large: %d bytes", lightList.Body.Len())
	}
	t.Logf("long-content payload: full list=%d bytes, light list=%d bytes; full search=%d bytes, light search=%d bytes",
		fullList.Body.Len(), lightList.Body.Len(), full.Body.Len(), light.Body.Len())

	measure := func(list bool) time.Duration {
		var total time.Duration
		for i := 0; i < 5; i++ {
			rec := httptest.NewRecorder()
			start := time.Now()
			if list {
				a.listMemories(rec, httptest.NewRequest(http.MethodGet, "/api/v1/memories?project_id="+project+"&view=light", nil))
			} else {
				a.searchMemories(rec, httptest.NewRequest(http.MethodPost, "/api/v1/memories/search",
					strings.NewReader(`{"project_id":"`+project+`","query":"tail-keyword-marker","view":"light"}`)))
			}
			total += time.Since(start)
		}
		return total / 5
	}
	t.Logf("light projection local handler mean: list=%s search=%s (single memory, in-process httptest)",
		measure(true), measure(false))

	detail := callManagement(t, a, http.MethodGet, "/api/v1/memories/long-memory?project_id="+project, "", a.getMemory, false)
	if detail.Code != http.StatusOK {
		t.Fatalf("detail: %d %s", detail.Code, detail.Body)
	}
	var detailBody map[string]any
	if err := json.Unmarshal(detail.Body.Bytes(), &detailBody); err != nil {
		t.Fatal(err)
	}
	if content, _ := detailBody["content"].(string); content != longContent {
		t.Fatalf("detail content truncated: got %d bytes want %d", len(content), len(longContent))
	}
	if summary, _ := detailBody["summary"].(string); summary != "概要只描述开头" {
		t.Fatalf("detail summary = %q", summary)
	}

	other := createManagementProject(t, a, "other-project")
	crossProject := callManagement(t, a, http.MethodGet, "/api/v1/memories/long-memory?project_id="+other, "", a.getMemory, false)
	if crossProject.Code != http.StatusNotFound {
		t.Fatalf("cross-project detail status=%d body=%s", crossProject.Code, crossProject.Body)
	}
}
