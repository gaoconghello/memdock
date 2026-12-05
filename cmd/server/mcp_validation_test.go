package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidateMCPArgumentsRejectsMissingAndMalformedFields(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{"search missing query", "{\"project_id\":\"p1\"}"},
		{"search query has wrong type", "{\"project_id\":\"p1\",\"query\":7}"},
		{"search limit has wrong type", "{\"project_id\":\"p1\",\"query\":\"note\",\"limit\":\"5\"}"},
		{"save missing project", "{\"title\":\"title\",\"content\":\"body\"}"},
		{"save content has wrong type", "{\"project_id\":\"p1\",\"title\":\"title\",\"content\":7}"},
		{"save tags contain non-string", "{\"project_id\":\"p1\",\"title\":\"title\",\"content\":\"body\",\"tags\":[\"ok\",2]}"},
		{"list missing project", "{}"},
		{"list status has wrong type", "{\"project_id\":\"p1\",\"status\":1}"},
		{"update missing id", "{\"project_id\":\"p1\",\"title\":\"new\"}"},
		{"update has no fields", "{\"id\":\"mem1\",\"project_id\":\"p1\"}"},
		{"update tags cannot be null", "{\"id\":\"mem1\",\"project_id\":\"p1\",\"tags\":null}"},
		{"delete missing action", "{\"id\":\"mem1\",\"project_id\":\"p1\"}"},
		{"delete invalid action", "{\"id\":\"mem1\",\"project_id\":\"p1\",\"action\":\"purge\"}"},
		{"delete action has wrong type", "{\"id\":\"mem1\",\"project_id\":\"p1\",\"action\":true}"},
		{"project info id has wrong type", "{\"project_id\":[]}"},
		{"unknown argument", "{\"project_id\":\"p1\",\"query\":\"x\",\"unexpected\":true}"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var args map[string]json.RawMessage
			if err := json.Unmarshal([]byte(tc.raw), &args); err != nil {
				t.Fatal(err)
			}
			name := "memory_search"
			switch tc.name {
			case "save missing project", "save content has wrong type", "save tags contain non-string":
				name = "memory_save"
			case "list missing project", "list status has wrong type":
				name = "memory_list"
			case "update missing id", "update has no fields", "update tags cannot be null":
				name = "memory_update"
			case "delete missing action", "delete invalid action", "delete action has wrong type":
				name = "memory_delete"
			case "project info id has wrong type":
				name = "project_info"
			}
			if err := validateMCPArguments(name, args); err == nil {
				t.Fatalf("accepted invalid arguments: %s", tc.raw)
			}
		})
	}
}

func TestValidateMCPArgumentsAcceptsValidToolCalls(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{"memory_search", `{"project_id":"p1","query":"search","limit":5}`},
		{"memory_save", `{"project_id":"p1","title":"title","content":"body","tags":["tag"]}`},
		{"memory_list", `{"project_id":"p1","status":"deleted"}`},
		{"memory_update", `{"id":"mem1","project_id":"p1","tags":[]}`},
		{"memory_delete", `{"id":"mem1","project_id":"p1","action":"delete"}`},
		{"memory_delete restore", `{"id":"mem1","project_id":"p1","action":"restore"}`},
		{"project_info", `{"project_id":"p1"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			name := tc.name
			if name == "memory_delete restore" {
				name = "memory_delete"
			}
			var args map[string]json.RawMessage
			if err := json.Unmarshal([]byte(tc.raw), &args); err != nil {
				t.Fatal(err)
			}
			if err := validateMCPArguments(name, args); err != nil {
				t.Fatalf("rejected valid arguments: %v", err)
			}
		})
	}
}

func TestMCPRecallToolsGuideSummaryFirstReads(t *testing.T) {
	descriptions := map[string]string{}
	for _, tool := range mcpTools() {
		name, _ := tool["name"].(string)
		description, _ := tool["description"].(string)
		descriptions[name] = description
	}
	for _, tc := range []struct {
		tool     string
		required []string
	}{
		{
			tool: "memory_search",
			required: []string{
				"project_id",
				"Search only when the user asked to consult MemDock for the current task",
				"If the summary or snippet already answers the question, answer without memory_get",
				"same verified project_id",
				"most relevant result first",
				"recall never writes",
			},
		},
		{
			tool: "memory_list",
			required: []string{
				"project_id",
				"List only when the user asked to consult MemDock for the current task",
				"Use summary or excerpt to decide whether the body is needed",
				"most relevant id first",
			},
		},
		{
			tool: "memory_get",
			required: []string{
				"same verified project_id",
				"Read in exactly two cases: the user explicitly asked to read a specific memory ID, or a search/list summary is insufficient",
				"When the user gives an ID, read that ID directly with the verified project_id without searching first",
				"read further results only if still insufficient",
				"Neither case needs a second confirmation",
				"never read without user authorization",
				"recall never writes",
			},
		},
	} {
		description := descriptions[tc.tool]
		if description == "" {
			t.Errorf("%s has no description", tc.tool)
			continue
		}
		for _, want := range tc.required {
			if !strings.Contains(description, want) {
				t.Errorf("%s description missing recall guidance %q", tc.tool, want)
			}
		}
	}
	if strings.Contains(descriptions["memory_get"], "every result") {
		t.Error("memory_get description still encourages batch reads")
	}
}
