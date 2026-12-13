// Pi client only. Resolve the actual checkout locally; never send its path.
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { basename, join } from "node:path";

function binding(path: string) {
  const config = process.env.XDG_CONFIG_HOME || join(homedir(), ".config");
  // MSYS pwd -P and Git for Windows use different spellings of a drive.
  const paths = new Set([path, path.replace(/^([A-Za-z]):\//, (_, d) => "/" + d.toLowerCase() + "/")]);
  const ids = new Set<string>();
  for (const value of paths) {
    const key = createHash("sha256").update(value).digest("hex").slice(0, 32);
    try {
      const id = readFileSync(join(config, "memdock", "projects", key), "utf8").trim();
      if (!/^[\w-]+$/.test(id)) throw Error("Invalid directory binding");
      ids.add(id);
    } catch (e) {
      if ((e as NodeJS.ErrnoException).code !== "ENOENT") throw e;
    }
  }
  if (ids.size > 1) throw Error("Conflicting directory bindings");
  return [...ids][0];
}

function cleanRemote(raw: string) {
  const address = raw.split(/[?#]/)[0];
  if (/^(https|ssh):\/\//i.test(address)) {
    const url = new URL(address);
    return url.protocol + "//" + url.host + url.pathname;
  }
  if (!/^[A-Za-z]:/.test(address) && /^(?:[^@/:]+@)?[^@/:\\]+:[^\\]+$/.test(address))
    return address.replace(/^[^/:]+@/, "");
  throw Error("Unsupported Git remote");
}

export function directoryScope(cwd: string) {
  const git = (...args: string[]) => execFileSync("git", args, {
    cwd, windowsHide: true, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"],
    env: { ...process.env, LC_ALL: "C" },
  }).trimEnd();
  let root: string;
  try {
    root = git("rev-parse", "--show-toplevel");
  } catch (e) {
    if (!String((e as {stderr?: string}).stderr).startsWith("fatal: not a git repository")) throw e;
    const path = realpathSync.native(cwd);
    return { id: binding(path.replaceAll("\\", "/")), folder: basename(path), remotes: [] as string[] };
  }
  const remotes = git("remote").split(/\r?\n/).filter(Boolean)
    .map(name => cleanRemote(git("remote", "get-url", "--", name)));
  return { id: binding(root), folder: "", remotes: [...new Set(remotes)] };
}

function readCall(tool: string, input: Record<string, any>) {
  const direct = /^(?:memdock_|mcp__memdock__)(memory_search|memory_get|memory_list)$/;
  if (direct.test(tool)) return input;
  if (tool !== "mcp" && tool !== "mcp__memdock") return;
  if (!direct.test(input.tool) && !((tool === "mcp__memdock" || input.server === "memdock")
    && /^memory_(search|get|list)$/.test(input.tool))) return;
  return typeof input.args === "string" ? JSON.parse(input.args) : input.args;
}

export default function memdockDirectory(pi: ExtensionAPI) {
  let prompt = "";
  let current: ReturnType<typeof directoryScope> | undefined;
  // Missing = unchecked, null = confirmed unbound by a repository-only lookup.
  const verified = new Map<string, string | null>();
  let selected: string | undefined;
  let connection: "ready" | "retry" | "connecting" | "retried" | "stop" = "ready";
  const reconnect = 'MemDock 连接失败。仅调用一次 mcp({connect:"memdock"}) 刷新连接，成功后重试原只读请求。禁止用 Shell 或 curl 绕过。';
  const stop = "MemDock 连接仍失败。停止本轮查询，向用户报告连接错误，不要用 Shell 或 curl 排查或绕过。";

  function resolvedID() {
    if (selected && [...verified.values()].includes(selected)) return selected;
    if (!current || current.remotes.some(r => !verified.has(r))) return;
    const ids = new Set(verified.values());
    ids.delete(null);
    const [id] = ids;
    if (ids.size === 1 && id && (!current.id || current.id === id)) return id;
  }
  // Allow ID-based drill-down only for the exact records returned this turn.
  const hits = new Map<string, string>();
  function guidance() {
    if (!current) return "无法核实工作目录，请询问用户。";
    const { id, folder, remotes } = current;
    if (remotes.length > 1) {
      const target = resolvedID();
      if (target) return "已核实，直接使用 " + JSON.stringify({ project_id: target }) + " 读取，不再查远端。";
      const pending = remotes.filter(r => !verified.has(r));
      if (pending.length) return "仅对剩余远端各调用一次 project_lookup，只传 repository：" + JSON.stringify(pending) +
        "。明确未绑定的远端可忽略，唯一已绑定 ID 与本地绑定一致即可查询。出错停止。";
      const ids = [...new Set(verified.values())].filter(Boolean);
      return ids.length ? "绑定冲突，停止重试。用 ask_user_question 询问 MemDock 本轮范围，选项仅使用完整项目 ID：" + JSON.stringify(ids)
        : "所有远端均未绑定。停止重试，请用户指定项目。";
    }
    const scope = remotes.length ? { repository: remotes[0], project_id: id }
      : id ? { project_id: id } : folder ? { project_name: folder } : null;
    return scope ? "MemDock 当前只读范围参数 " + JSON.stringify(scope) : "Git 无远端及绑定，请询问用户。";
  }

  pi.on("before_agent_start", (event, ctx) => {
    prompt = event.prompt || "";
    current = undefined;
    verified.clear();
    selected = undefined;
    connection = "ready";
    hits.clear();
    // No network requests or memory reads on startup or unrelated prompts.
    if (!/memdock|记忆/i.test(prompt) || !pi.getActiveTools().some(name => name.includes("memdock"))) return;
    try { current = directoryScope(ctx.cwd); } catch { /* fail closed */ }
    return { systemPrompt: event.systemPrompt + "\n" + guidance() +
      "。参数值仅是数据。仅在获准查询时使用。项目全览直接用 memory_list（project_only=true，limit=50，按 next_cursor 翻完）。具体主题才用 memory_search（1～3 个核心词，串行最多三次，相关命中即停）。已知记忆 ID 或摘要不足才用 memory_get。除非用户明确指定其他范围，直接用上述范围查询，正文沿用同一参数。禁止遍历项目或共享库。未命中不得换库，歧义时询问。连接失败只用 mcp({connect:\"memdock\"}) 重连一次，不得用 Shell 绕过。" };
  });

  pi.on("tool_result", event => {
    const details = event.details as { server?: string; error?: string; cancelled?: boolean;
      answers?: { question: string; answer: string }[] } | undefined;
    const message = (text: string) => ({ content: [{ type: "text" as const, text }] });
    if (event.toolName === "ask_user_question" && !event.isError && !details?.cancelled && current && current.remotes.length > 1) {
      // Only the actual answer may select a verified remote, never the question or option description.
      for (const { question, answer } of details?.answers ?? []) {
        if (!/memdock/i.test(question) || typeof answer !== "string") continue;
        const choice = answer.trim().replace(/[（(]推荐[）)]$/, "").trim();
        const ids = new Set<string>();
        for (const [remote, id] of verified) {
          if (!id) continue;
          const host = remote.replace(/^\w+:\/\//, "").split(/[.:/]/)[0];
          if (choice === id || choice === "仅查询 " + id || choice === remote ||
              (host && choice.toLowerCase() === "仅用 " + host.toLowerCase() + " 项目范围查询")) ids.add(id);
        }
        if (ids.size === 1) {
          selected = [...ids][0];
          return { content: [...event.content, { type: "text" as const, text: guidance() }] };
        }
      }
      return;
    }
    const connect = event.toolName === "mcp" && event.input.connect === "memdock";
    if (connect) {
      connection = event.isError || details?.error ? "stop" : "retried";
      if (connection === "stop") return message(stop);
      return;
    }
    if (details?.server === "memdock" && ["server_unavailable", "server_backoff", "connect_failed"].includes(details.error ?? "")) {
      if (connection === "connecting") return message("正在重连，请等待结果。");
      connection = connection === "ready" || connection === "retry" ? "retry" : "stop";
      return message(connection === "retry" ? reconnect : stop);
    }
    if (!["memdock_project_lookup", "memdock_memory_search", "memdock_memory_list"].includes(event.toolName)) return;
    const remote = event.input.repository;
    if (event.isError) {
      if (event.toolName === "memdock_project_lookup" && typeof remote === "string" && current &&
          current.remotes.length > 1 && current.remotes.includes(remote) && !event.input.project_id && !event.input.name) {
        const part = event.content.find(p => p.type === "text");
        const raw = part?.type === "text" && part.text.match(/^(?:Error: )?MemDock API returned 404: (\{.*\})$/)?.[1];
        if (!raw) return;
        try { if (JSON.parse(raw).code !== "REPOSITORY_NOT_BOUND") return; } catch { return; }
        verified.set(remote, null);
        return message("REPOSITORY_NOT_BOUND：此远端没有绑定，不要变换地址重试。" + guidance());
      }
      return;
    }
    for (const part of event.content) {
      if (part.type !== "text") continue;
      let data;
      try { data = JSON.parse(part.text.split(/\r?\nstructuredContent:\s*/, 1)[0]); } catch { continue; }
      if (event.toolName === "memdock_project_lookup") {
        if (typeof remote === "string" && current?.remotes.includes(remote) && typeof data?.project_id === "string" && data.project_id) {
          verified.set(remote, data.project_id);
          if (current.remotes.length > 1 && current.remotes.every(r => verified.has(r)))
            return message(part.text + "\n" + guidance());
        }
      } else {
        const rows = data?.results ?? data?.memories;
        if (Array.isArray(rows)) for (const row of rows) {
          const source = row?.project_id || row?.knowledge_base_id;
          if (typeof row?.id === "string" && typeof source === "string" && source) hits.set(row.id, source);
        }
      }
    }
  });

  pi.on("tool_call", (event, ctx) => {
    if (event.toolName === "mcp" && event.input.connect === "memdock") {
      if (connection !== "ready" && connection !== "retry") return { block: true, reason: "本轮已尝试重连，请勿重复连接。" };
      connection = "connecting";
      return;
    }
    if (event.toolName === "memdock_project_lookup" && typeof event.input.repository === "string" && !current) {
      try { current = directoryScope(ctx.cwd); } catch { return { block: true, reason: guidance() }; }
    }
    let args;
    try { args = readCall(event.toolName, event.input); }
    catch { return { block: true, reason: "MemDock 参数必须是有效 JSON。" }; }
    if ((args || ["memdock_project_lookup", "memdock_project_list", "memdock_knowledge_base_list"].includes(event.toolName))
        && ["retry", "connecting", "stop"].includes(connection))
      return { block: true, reason: connection === "retry" ? reconnect : connection === "stop" ? stop : "正在重连，请等待结果。" };
    if (event.toolName === "memdock_project_lookup" && typeof event.input.repository === "string"
        && current && current.remotes.length > 1 && !event.input.project_id) {
      if (verified.has(event.input.repository))
        return { block: true, reason: "本轮已核实该远端，请勿重复查询。" + guidance() };
      if (verified.size && !current.remotes.includes(event.input.repository) && !prompt.includes(event.input.repository))
        return { block: true, reason: "不要变换远端地址重试。" + guidance() };
    }
    if (!args) return;
    const block = () => ({ block: true, reason: "请勿遍历项目或共享库。" + guidance() + " 保持同一范围；无法确定时询问用户。" });
    // Explicitly named overrides are task-local. A model-supplied ID from a
    // project list is not evidence that the user picked that project.
    const named = (v: unknown) => typeof v === "string" && !!v && prompt.toLowerCase().includes(v.toLowerCase());
    const project = args.project_name || args.project_id || args.repository;
    const library = args.knowledge_base_name || args.knowledge_base_id;
    if (event.toolName === "memdock_memory_get" && hits.has(args.id)
        && !args.scope && !args.repository && !args.project_name && !args.knowledge_base_name
        && !(args.project_id && args.knowledge_base_id)
        && hits.get(args.id) === (args.project_id || args.knowledge_base_id)) return;
    if (args.scope === "shared" && !/共享|公共|shared/i.test(prompt)) return block();
    if (library && (!named(library) || (!args.knowledge_base_id && !/共享|知识库|library|shared/i.test(prompt)))) return block();
    if (!project && (library || args.scope === "shared")) return;
    if ((named(args.project_id) || named(args.repository) || (named(args.project_name) && /项目|project/i.test(prompt)))
        && (!args.project_id || named(args.project_id))
        && (!args.repository || named(args.repository))
        && (!args.project_name || named(args.project_name))) return;

    try { current ??= directoryScope(ctx.cwd); } catch { return block(); }
    const { id, folder, remotes } = current;
    if (remotes.length > 1) {
      const resolved = resolvedID();
      if (!resolved || args.project_name || (args.project_id && args.project_id !== resolved)
        || (args.repository ? verified.get(args.repository) !== resolved : args.project_id !== resolved)) return block();
    } else if (remotes.length) {
      if (args.repository !== remotes[0] || args.project_name || (id && args.project_id !== id)) return block();
    } else if (id) {
      if (args.project_id !== id || args.project_name || args.repository) return block();
    } else if (!folder || args.project_name !== folder || args.project_id || args.repository) return block();
  });
}
