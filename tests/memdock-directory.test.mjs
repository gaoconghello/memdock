import test from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdirSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import register from "../extensions/memdock-directory.ts";

test("Pi scopes reads to the physical directory or verified checkout", t => {
  const tmp = mkdtempSync(join(tmpdir(), "memdock-scope-"));
  const old = process.env.XDG_CONFIG_HOME;
  process.env.XDG_CONFIG_HOME = tmp;
  t.after(() => {
    if (old === undefined) delete process.env.XDG_CONFIG_HOME;
    else process.env.XDG_CONFIG_HOME = old;
    rmSync(tmp, { recursive: true, force: true });
  });
  const ctx = { cwd: join(tmp, "gaoco") };
  mkdirSync(ctx.cwd);
  const hooks = {};
  register({ on: (name, fn) => { hooks[name] = fn; }, getActiveTools: () => ["memdock_memory_search"] });
  const start = (prompt = "查 MemDock openclaw 登录") => hooks.before_agent_start({ prompt, systemPrompt: "" }, ctx);
  const blocked = (input, toolName = "memdock_memory_search") => !!hooks.tool_call({ toolName, input }, ctx)?.block;
  const result = (toolName, input, data) => hooks.tool_result({
    toolName, input, content: [{ type: "text", text: JSON.stringify(data) }],
  });
  const folder = { project_name: "gaoco" };
  const prompt = start("总结 MemDock 里本项目的所有记忆").systemPrompt;
  assert.match(prompt, /"project_name":"gaoco"/);
  assert.match(prompt, /memory_list.*project_only=true.*next_cursor/);
  assert.equal(blocked({ ...folder, project_only: true, limit: 50 }, "memdock_memory_list"), false);
  assert.equal(blocked({ project_name: "other" }, "memdock_memory_list"), true);
  assert.equal(blocked(folder), false);
  for (const input of [{ project_id: "prj_a" }, { project_name: "openclaw" }, { knowledge_base_id: "kb_b" }, { scope: "shared" }])
    assert.equal(blocked(input), true);
  assert.equal(blocked({ server: "memdock", tool: "memory_search", args: '{"project_id":"prj_a"}' }, "mcp"), true);
  result("memdock_memory_search", folder, { results: [{ id: "mem_a", project_id: "prj_a" }] });
  const get = { id: "mem_a", project_id: "prj_a" };
  assert.equal(blocked(get, "memdock_memory_get"), false);
  assert.equal(blocked({ ...get, project_id: "prj_b" }, "memdock_memory_get"), true);
  start();
  assert.equal(blocked(get, "memdock_memory_get"), true);
  const page = JSON.stringify({ memories: [{ id: "mem_a", project_id: "prj_a" }] });
  hooks.tool_result({ toolName: "memdock_memory_list", input: folder,
    content: [{ type: "text", text: page + "\nstructuredContent:\n" + page }] });
  assert.equal(blocked(get, "memdock_memory_get"), false);
  start("查 MemDock 的 pulse 项目");
  assert.equal(blocked({ project_name: "pulse" }), false);

  const git = (...args) => execFileSync("git", args, { cwd: ctx.cwd, encoding: "utf8" }).trim();
  git("init", "-q");
  start();
  assert.equal(blocked(folder), true);
  const dir = join(tmp, "memdock", "projects");
  mkdirSync(dir, { recursive: true });
  const key = createHash("sha256").update(git("rev-parse", "--show-toplevel")).digest("hex").slice(0, 32);
  writeFileSync(join(dir, key), "prj_a");
  start();
  assert.equal(blocked({ project_id: "prj_a" }), false);
  const origin = "https://example.org/team/repo.git";
  git("remote", "add", "origin", origin.replace("//", "//user:secret@"));
  ctx.cwd = join(realpathSync(ctx.cwd), "nested");
  mkdirSync(ctx.cwd);
  assert.doesNotMatch(start().systemPrompt, /secret/);
  assert.equal(blocked(folder), true);
  assert.equal(blocked({ repository: origin }), true);
  assert.equal(blocked({ repository: origin, project_id: "prj_a" }), false);
  const other = "gitee.com:team/repo.git";
  git("remote", "add", "mirror", "git@" + other);
  start();
  const lookup = (repository, project_id) => result("memdock_project_lookup", { repository }, { project_id });
  lookup(origin, "prj_a");
  assert.equal(blocked({ project_id: "prj_a" }), true);
  lookup(other, "prj_b");
  assert.equal(blocked({ project_id: "prj_a" }), true);
  start();
  lookup(origin, "prj_b");
  lookup(other, "prj_b");
  assert.equal(blocked({ project_id: "prj_b" }), true);
  assert.equal(blocked({ project_id: "prj_a" }), true);
  start();
  lookup(origin, "prj_a");
  lookup(other, "prj_a");
  assert.equal(blocked({ project_id: "prj_a" }), false);

  const unbound = (repository, extra = {}) => hooks.tool_result({
    toolName: "memdock_project_lookup", input: { repository, ...extra }, isError: true,
    content: [{ type: "text", text: 'Error: MemDock API returned 404: {"code":"REPOSITORY_NOT_BOUND"}' }],
  });
  const choose = (answer, cancelled = false) => hooks.tool_result({
    toolName: "ask_user_question", content: [], details: { cancelled, answers: [{ question: "MemDock 选择 prj_a 或 prj_b？", answer }] },
  });
  start();
  lookup(origin, "prj_a");
  unbound(other, { project_id: "prj_a" });
  assert.equal(blocked({ project_id: "prj_a" }), true);
  const hint = unbound(other);
  assert.match(hint.content[0].text, /prj_a/);
  assert.equal(blocked({ project_id: "prj_a" }, "memdock_memory_list"), false);
  assert.equal(blocked({ repository: origin }), false);
  assert.equal(blocked({ repository: other }), true);
  assert.equal(blocked({ repository: other }, "memdock_project_lookup"), true);
  start();
  unbound(origin);
  unbound(other);
  assert.equal(blocked({ project_id: "prj_a" }), true);
  start();
  lookup(origin, "prj_a");
  lookup(other, "prj_b");
  choose("prj_b", true);
  choose("先绑定其他仓库");
  assert.equal(blocked({ project_id: "prj_b" }), true);
  choose("不使用 prj_b");
  assert.equal(blocked({ project_id: "prj_b" }), true);
  choose("仅用 gitee 项目范围查询（推荐）");
  assert.equal(blocked({ project_id: "prj_b" }), false);
  start();
  lookup(origin, "prj_a");
  lookup(other, "prj_b");
  choose("仅查询 prj_b");
  assert.equal(blocked({ project_id: "prj_b" }), false);
  assert.equal(blocked({ project_id: "prj_a" }), true);
  start();
  assert.equal(blocked({ project_id: "prj_b" }), true);
  lookup(origin, "prj_a");
  const failed = () => hooks.tool_result({ toolName: "memdock_project_lookup", input: { repository: other },
    details: { server: "memdock", error: "server_unavailable" }, isError: false, content: [] });
  assert.match(failed().content[0].text, /connect/);
  assert.equal(blocked({ project_id: "prj_a" }), true);
  const connect = { connect: "memdock" };
  assert.equal(blocked(connect, "mcp"), false);
  hooks.tool_result({ toolName: "mcp", input: connect, details: { server: "memdock", mode: "list" } });
  assert.equal(blocked({ repository: other }, "memdock_project_lookup"), false);
  assert.equal(blocked({ project_id: "prj_a" }), true);
  assert.match(failed().content[0].text, /停止/);
  assert.equal(blocked(connect, "mcp"), true);
  assert.equal(blocked({ repository: other }, "memdock_project_lookup"), true);
  start();
  failed();
  assert.equal(blocked(connect, "mcp"), false);
  const unavailable = hooks.tool_result({ toolName: "mcp", input: connect, isError: false,
    details: { server: "memdock", error: "connect_failed" } });
  assert.match(unavailable.content[0].text, /停止/);
  assert.equal(blocked(connect, "mcp"), true);
  assert.equal(blocked({ project_id: "prj_a" }), true);
  start();
  assert.equal(blocked({ repository: other }, "memdock_project_lookup"), false);
});
