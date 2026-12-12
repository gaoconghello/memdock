package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestProjectIdentification(t *testing.T) {
	for _, path := range []string{"D:/Project/pulse", `C:\work\app`, "/home/user/app", `\\server\app`, "./app", "../app", "file:///repo"} {
		if _, err := normalizeRepository(path); err == nil {
			t.Errorf("accepted local path %q", path)
		}
	}
	a := newMCPTestApp(t)
	id := createManagementProject(t, a, "pulse")
	patch := func(payload string) {
		t.Helper()
		w := callManagement(t, a, "PATCH", "/api/v1/projects/"+id, payload, a.renameProject, true)
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	patch(`{"description":"语音社交平台","aliases":[" 语音房 ","语音房","Live"]}`)
	patch(`{"name":"Pulse Service"}`)
	for _, tool := range []string{"project_info", "project_list"} {
		args := "{}"
		if tool == "project_info" {
			args = `{"project_id":"` + id + `"}`
		}
		result, err := callMCPToolResult(t, a, tool, args)
		data, _ := json.Marshal(result)
		if err != nil || !strings.Contains(string(data), `"aliases":["语音房","Live"]`) || !strings.Contains(string(data), "语音社交平台") {
			t.Fatalf("%s %s %v", tool, data, err)
		}
	}
	for _, name := range []string{"语音房", "live", "pulse service"} {
		result, err := callMCPToolResult(t, a, "project_lookup", `{"name":"`+name+`"}`)
		if err != nil || string(result["project_id"]) != `"`+id+`"` {
			t.Fatalf("name=%s result=%s err=%v", name, result, err)
		}
	}
	other := createManagementProject(t, a, "Live")
	if _, err := a.db.Exec("INSERT INTO repositories(canonical,project_id) VALUES('host/b',?)", other); err != nil {
		t.Fatal(err)
	}
	for payload, want := range map[string]int{
		`{"name":"live"}`: 409, `{"name":"语音"}`: 404, `{"name":"live","repository":"https://host/b"}`: 400,
		`{"project_id":"` + id + `","repository":"https://host/b"}`:    404,
		`{"project_id":"` + other + `","repository":"git@host:b.git"}`: 200,
	} {
		w := callManagement(t, a, "POST", "/api/v1/projects/lookup", payload, a.lookupProject, false)
		if w.Code != want {
			t.Errorf("%s got %d want %d", payload, w.Code, want)
		}
	}
	patch(`{"aliases":[]}`)
	if _, err := callMCPToolResult(t, a, "project_lookup", `{"name":"语音房"}`); err == nil {
		t.Fatal("cleared alias still resolves")
	}
}

func TestRecallRankingAndScope(t *testing.T) {
	a := newMCPTestApp(t)
	p := createManagementProject(t, a, "app")
	other := createManagementProject(t, a, "other")
	kb := createSharedKnowledgeBase(t, a, "shared")
	insertTestMemory(t, a, "target", p, "", "登录鉴权", "JWT 刷新规则", "令牌轮换", "2024")
	insertTestMemory(t, a, "foreign", other, "", "登录鉴权", "JWT", "令牌轮换", "2027")
	for i := 0; i < 6; i++ {
		insertTestMemory(t, a, fmt.Sprint("shared", i), "", kb, "通用规范", "顺带提到登录鉴权", "", fmt.Sprint(2025+i))
	}
	exec := func(sql string) {
		t.Helper()
		if _, err := a.db.Exec(sql); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE memories SET category='认证' WHERE id='target'; INSERT INTO memory_tags VALUES('target','access_token')")
	check := func(q, extra, first string, n int) {
		t.Helper()
		r, err := callMCPToolResult(t, a, "memory_search", `{"project_id":"`+p+`","query":"`+q+`"`+extra+`}`)
		var items []searchResult
		if err != nil || json.Unmarshal(r["results"], &items) != nil || len(items) != n || (n > 0 && items[0].ID != first) {
			t.Fatalf("%s %s: %s %v", q, extra, r["results"], err)
		}
		for _, item := range items {
			if item.ProjectID == other {
				t.Fatal("cross-project result")
			}
		}
	}
	// Equal relevance must prefer local knowledge over newer shared records.
	insertTestMemory(t, a, "localTie", p, "", "本地", "相同检索词", "", "2024")
	insertTestMemory(t, a, "sharedTie", "", kb, "共享", "相同检索词", "", "2025")
	check("相同检索词", "", "localTie", 2)
	check("相同", "", "localTie", 2)
	check("登录鉴权", "", "target", 5)
	check("登录", "", "target", 5)
	check("登录鉴权", `,"sort":"updated_at"`, "shared5", 5)
	check("登录鉴权", `,"project_only":true`, "target", 1)
	check("登录鉴权", `,"category":"认证"`, "target", 1)
	check("登录 JWT", "", "target", 1)
	check("令牌轮换", "", "target", 1)
	check("令牌 access_token", "", "target", 1)
	check("access_token", "", "target", 1)
	check("%", "", "", 0)
	check("_", "", "target", 1)
	exec("DELETE FROM memories WHERE id IN ('localTie','sharedTie')")
	exec("UPDATE memory_tags SET tag='新标记' WHERE memory_id='target'")
	check("access_token", "", "", 0)
	check("新标记", "", "target", 1)
	exec("DELETE FROM memory_tags; UPDATE memories SET summary='新概要' WHERE id='target'")
	check("新标记", "", "", 0)
	check("令牌轮换", "", "", 0)
	check("新概要", "", "target", 1)
	exec("UPDATE memories SET status='deleted' WHERE id='target'")
	check("新概要", "", "", 0)
	exec("UPDATE memories SET status='active' WHERE id='target'")
	check("新概要", "", "target", 1)
	for _, extra := range []string{`"project_only":true`, `"category":"认证"`} {
		r, err := callMCPToolResult(t, a, "memory_list", `{"project_id":"`+p+`",`+extra+`}`)
		var items []searchResult
		if err != nil || json.Unmarshal(r["memories"], &items) != nil || len(items) != 1 || items[0].ID != "target" {
			t.Fatalf("list %s %s %v", extra, r, err)
		}
	}
	for _, tool := range []string{"memory_list", "memory_search"} {
		prefix := `{"project_id":"` + p + `",`
		if tool == "memory_search" {
			prefix += `"query":"登录",`
		}
		for _, extra := range []string{`"project_only":"true"`, `"project_only":true,"knowledge_base_id":"` + kb + `"`} {
			if _, err := callMCPToolResult(t, a, tool, prefix+extra+"}"); err == nil {
				t.Errorf("%s accepted %s", tool, extra)
			}
		}
	}
}

// Ten topics, three fixed keyword queries per topic. No model-generated queries.
func TestRecallThirtyQueries(t *testing.T) {
	a := newMCPTestApp(t)
	p := createManagementProject(t, a, "samples")
	samples := [][5]string{
		{"钱包延迟入账", "收入待结算", "income_pending", "钱包 入账", "收入 pending"},
		{"语音房主动下麦", "用户离开麦位", "downMic", "语音房 下麦", "麦位 downMic"},
		{"后台状态开关", "独立状态列", "Switch", "后台 开关", "状态列 Switch"},
		{"农历生日转换", "处理闰月", "lunarBirthday", "农历 转换", "闰月 lunar"},
		{"项目记忆隔离", "仅当前项目", "project_only", "项目 隔离", "当前 project"},
		{"登录鉴权规则", "令牌轮换", "refreshToken", "登录 鉴权", "令牌 Token"},
		{"支付订单回调", "签名校验", "paymentNotify", "支付 回调", "签名 Notify"},
		{"数据库备份", "恢复快照", "sqliteBackup", "数据库 备份", "快照 sqlite"},
		{"直播结束清理", "停止推流", "stopPublishing", "直播 清理", "推流 publishing"},
		{"共享库标签", "分类筛选", "knowledge_base", "共享库 标签", "分类 base"},
	}
	for i, s := range samples {
		insertTestMemory(t, a, fmt.Sprint(i), p, "", s[0], s[2], s[1], "2026")
	}
	for i, s := range samples {
		for _, q := range []string{s[0], s[3], s[4]} {
			t.Run(q, func(t *testing.T) {
				r, err := callMCPToolResult(t, a, "memory_search", `{"project_id":"`+p+`","query":"`+q+`"}`)
				var items []searchResult
				if err != nil || json.Unmarshal(r["results"], &items) != nil || len(items) == 0 || items[0].ID != fmt.Sprint(i) {
					t.Fatalf("%s %v", r, err)
				}
			})
		}
	}
}
