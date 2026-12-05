package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWebEditorWiresMemorySummary(t *testing.T) {
	rec := httptest.NewRecorder()
	(&app{}).webIndex(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("web index status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, required := range []string{
		// Composer exposes an optional summary with a byte-based limit hint.
		`<textarea id="summary" class="compact"`,
		"摘要（可选，最多 500 字节）",
		"summary:checkSummary($('#summary').value)",
		"$('#title').value=$('#summary').value=$('#content').value=''",
		// Lists render a non-empty summary; the body keeps its own rendering.
		"class=\"memory-summary\"",
		"${m.summary?",
		`<div class="memory-content">${esc(m.content)}</div>`,
		// Editing prefills the stored summary and always sends summary explicitly,
		// so title/tag-only edits cannot drop it and a cleared field clears it.
		"{label:'摘要（可选，最多 500 字节，留空清除）',value:m.summary||'',multiline:true}",
		"let [title,summary,content,tags]=values;summary=checkSummary(summary)",
		"{project_id:project(),title,summary,content,tags:tags.split(',')",
		// Front-end validation counts UTF-8 bytes, not characters.
		"new TextEncoder().encode(summary).length>500",
	} {
		if !strings.Contains(body, required) {
			t.Errorf("web editor missing summary wiring guard %q", required)
		}
	}
}

func TestWebEditorUsesPrivateAdminSessionAndUnifiedSecureCredential(t *testing.T) {
	rec := httptest.NewRecorder()
	(&app{}).webIndex(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("web index status = %d", rec.Code)
	}
	for _, required := range []string{
		"标签（逗号分隔，可留空清除）",
		"tags:tags.split(',').map(x=>x.trim()).filter(Boolean)",
		"Private 管理写入使用 HttpOnly 会话及 CSRF 防护",
		"MEMDOCK_ADMIN_PASSWORD",
		"X-MemDock-CSRF",
		"admin-change-password",
		"state.mode==='private'&&!state.admin",
		"Secure 模式：所有访问均需共享密钥；通过 HTTPS 直接读写。",
		"data-move=",
		"payload.target_project_id=value.slice(8)",
		"/api/v1/memories/'+encodeURIComponent(id)+'/move",
		"modal('移动记忆'",
	} {
		if !strings.Contains(rec.Body.String(), required) {
			t.Errorf("web editor missing expected regression guard %q", required)
		}
	}
	if strings.Contains(rec.Body.String(), "window.crypto.subtle") || strings.Contains(rec.Body.String(), "输入 MEMDOCK_APPROVAL_KEY") {
		t.Error("Private Console still depends on browser HMAC signing")
	}
}
