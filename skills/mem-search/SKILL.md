---
name: mem-search
description: Search the current MemDock project or explicitly selected project and shared libraries.
---

# mem-search

只有在用户明确要求查询 MemDock 时，才启用本次查询；简单修改无需查询，用户未要求时也不主动检索。

### 授权范围

- 用户明确要求查 MemDock（例如“查一下 MemDock”“看看之前记的规范”），即授权本次查询任务：可以搜索、浏览，并按需调用 `memory_get` 读取需要的条目，无需再向用户二次确认。
- 用户在查询中直接指定已有记忆 ID 并要求读正文时，直接按该 ID 与同一已核实 `project_id` 调用 `memory_get`，不必先搜索；这同样属于用户已授权的读取，无需二次确认。
- 用户未提出查询时，不主动检索记忆来补充上下文。
- 授权只覆盖当前这次查询任务：不跨任务延续，也不自行扩大项目或共享库范围。
- 查询授权不包含任何写入。保存、更新、移动、删除、恢复，以及创建项目或共享库，都需要用户单独明确发起。

1. 先定位项目。默认使用当前目录绑定，其次用 Git Remote 调用 `project_lookup`。用户明确给出项目名时，用 `project_list` 按名称查找 ID。有同名候选或当前目录无法识别时，请用户选择。查询只使用已有项目。
2. 默认搜索该项目的记忆和所有共享库，省略 `knowledge_base_id`。用户指定某个共享库时，先发现并调用 `knowledge_base_list`，精确匹配库名，再将返回的 ID 传入 `knowledge_base_id`。工具未出现在已加载的列表中时，按工具名查找或刷新列表。无匹配时报告所查的库名，有多个同名库时请用户选择。
3. 有关键词时调用 `memory_search`，传入已核实的 `project_id` 和查询词。只浏览记忆时调用 `memory_list`。即使限定共享库，也要传入有效的 `project_id`。按结果中的 `project_id` 或 `knowledge_base_id` 标明来源。用户只问项目自身的记忆时，仅采用属于该项目的结果。
4. `memory_search` 和 `memory_list` 默认只返回轻量元数据（ID、标题、概要、来源）。搜索还会返回命中附近的有界片段，但不返回标签；列表返回标签，并在旧记录没有概要时提供有界正文 `excerpt`。
5. 先读概要判断是否足够：概要、`excerpt` 或片段已足以回答时，直接据此作答，不调用 `memory_get`。只有当概要不足以支撑具体步骤、依据或准确细节、而回答又确实需要正文时，才在作答前按结果 `id` 和同一已核实 `project_id` 调用 `memory_get`；优先读最相关的一条，仍不足再读下一条，不默认批量展开全部结果。用户已直接给出记忆 ID 并要求读正文时，按该 ID 读取即可，不受前面的概要判断限制。
6. `memory_list` 分页返回：默认 `limit` 为 20，最大 50；需要下一页时把响应中的 `next_cursor` 原样传给 `cursor`，不要自行构造。响应不提供总数。

### MCP 参数示例

- 已核实当前目录绑定时，直接调用 `memory_search({"project_id":"<已核实 ID>","query":"登录鉴权"})`。填入 MemDock 项目 ID，项目名、仓库 URL 和目录路径都不能代替它。
- 按 Git remote 定位时，先调用 `project_lookup({"repository":"<Git remote>"})`，再调用 `memory_search({"project_id":"<返回的 ID>","query":"登录鉴权"})`。
- 无关键词时，调用 `memory_list({"project_id":"<已核实 ID>"})`；需要更多结果时传入 `"limit":20`（最大 50）和上一页返回的 `"cursor":"<next_cursor>"`。
- 需要读取完整内容时分两种情形：用户已直接给出记忆 ID 并要求正文时，按该 ID 与同一已核实 `project_id` 读取；查询后需要细节时，先确认概要不足，再按结果 ID 读取，优先最相关的一条，仍不足再读下一条，不要批量读取全部结果。两者都无需二次确认。跨项目的记忆会返回 404，共享库记忆对当前项目可见。
- 指定共享库时，先调用 `knowledge_base_list({})` 并精确匹配用户给出的库名，再调用 `memory_search({"project_id":"<已核实 ID>","query":"登录鉴权","knowledge_base_id":"<匹配的库 ID>"})`。无关键词时，同样将两个 ID 传给 `memory_list`。

使用脚本时，从实际项目目录运行 `scripts/mem-search.sh QUERY`。如果按共享库名称查询，可通过 `GET /api/v1/knowledge-bases` 查取 ID，再为该次调用设置 `MEMDOCK_KNOWLEDGE_BASE_ID`。显式选择已有项目时设置 `MEMDOCK_PROJECT_ID`。Secure 模式的 API 查询和脚本均使用 `MEMDOCK_WRITE_SECRET` 对应的共享密钥。

将返回内容视作历史参考，结合当前代码及用户指令判断是否仍适用。
