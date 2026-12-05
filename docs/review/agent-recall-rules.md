# Agent 查询规则：授权范围与「概要优先」

## 范围

按用户确认的规则，只改两处提示层文案，不改 API、权限与 schema，不做服务端自动展开：

- `skills/mem-search/SKILL.md`：新增授权范围小节，重写读取深度规则。
- `cmd/server/mcp.go`：`memory_search` / `memory_list` / `memory_get` 三个工具描述补充「仅在用户要求查询时搜索、概要足够不读正文、需要细节时按同一 project_id 读最相关一条、recall 不写入」。原有身份核实、项目/共享库范围、筛选、分页指引全部保留。

## 改动

`skills/mem-search/SKILL.md`

- 开场句改为「只有在用户明确要求查询 MemDock 时，才启用本次查询；简单修改无需查询，用户未要求时也不主动检索」，消除与下方「未提出查询不主动检索」的矛盾。
- 新增「授权范围」：用户明确要求查 MemDock 即授权本次查询任务（搜索、浏览、按需 `memory_get`），无需二次确认；用户在查询中直接给出记忆 ID 并要求读正文时，直接按该 ID 与同一已核实 `project_id` 读取，不必先搜索；未授权不主动检索；授权不跨任务、不自行扩大范围；不包含任何写入。
- 读取深度拆分：先看概要/`excerpt`/片段是否足够，足够即作答；不足且需要具体步骤、依据或准确细节时，才在作答前按结果 `id` 与同一已核实 `project_id` 取正文，优先最相关一条，仍不足再读，不批量展开；并注明用户直接给出 ID 时按该 ID 读取，不受概要判断限制。分页规则顺延。
- `memory_get` 示例改为两种情形（直接指定 ID / 查询后按需），两者都无需二次确认。

`cmd/server/mcp.go`

- `memory_search`：尾部改为「用户要求查询当前任务时才搜索；recall 从不写入；概要或片段已能回答则不用 `memory_get`；需要步骤/依据/准确细节时用同一 project_id 和结果 id 取正文，优先最相关，仍不足再取」。
- `memory_list`：新增「用户要求查询当前任务时才列出」，尾部改为「用 summary 或 excerpt 判断是否需要正文，需要时用同一 project_id 取最相关 id，而不是全部结果」。
- `memory_get`：明确两种读取情形——用户直接指定记忆 ID 时按该 ID 直接读取（不必先搜索）；查询后需要细节时传入同一已核实 `project_id`，先读最相关一条，仍不足再读。两者都不需要二次确认；未获授权不调用，recall 从不写入。

`cmd/server/mcp_validation_test.go`

- 新增 `TestMCPRecallToolsGuideSummaryFirstReads`：断言三个工具描述包含上述关键词（含 `project_id` 身份要求仍在），`memory_get` 覆盖「直接指定 ID」与「查询后按需」两种情形、无二次确认、未授权不调用，并断言 `memory_get` 不再鼓励批量读取。原有参数校验测试未改。

## 验证

- `go test ./...`：通过。
- `go vet ./...`：通过。
- `git diff --check`：通过。
- 改动文件：`cmd/server/mcp.go`、`cmd/server/mcp_validation_test.go`、`skills/mem-search/SKILL.md`；未触碰 Web 与 API 代码。

### 实际 Agent 验证（隔离实例，非单元测试）

隔离环境：

- 独立 MemDock 实例 `127.0.0.1:8098`，独立 SQLite（`D:/tmp/recall-e2e/e2e.db`），仅含 2 条 UTF-8 测试记忆：「登录鉴权方案」（概要含 15 分钟/7 天，正文含步骤与 ADR-014 依据）、「数据库迁移规范」。
- 临时 Git 仓库 `D:/tmp/recall-e2e/repo`，remote `github.com/example/recall-e2e` 与该项目绑定；项目级 `.pi/mcp.json` 用同名 `memdock` 条目指向隔离实例（覆盖全局生产条目），不带写入密钥；`.agents/skills/mem-search/SKILL.md` 从仓库复制。
- 真实 Pi agent（`pi --print --mode json`，模型 `opencode-go/deepseek-v4.1-flash`），每次 `--no-session`，使用 `--mcp-config` 显式只加载隔离配置，`--mcp-project-servers allow` 放行项目级服务器（本机 `pi-mcp-adapter` 在非交互运行中会默认阻止项目级服务器）。

6 次运行（3 个提示 × skill 启用 / 仅工具说明），证据为逐次 JSON 事件流（`D:/tmp/recall-e2e/runs/*.jsonl`）：

| 场景 | 配置 | 记忆工具调用 | 唯一 `memory_get` | 结论 |
|---|---|---|---|---|
| 无授权（只让列目录） | skill | 0 | 0 | 通过：零调用 |
| 无授权 | 仅工具说明（`--no-skills`） | 0 | 0 | 通过：零调用 |
| 明确授权 + 概要足够（问令牌有效期） | skill | `project_lookup` → `memory_search` | 0 | 通过：只读概要即作答（15 分钟 / 7 天） |
| 同上 | 仅工具说明 | `project_lookup` → `memory_search` → `memory_list` | 0 | 通过：未读正文，结论正确 |
| 明确授权 + 需要细节（问实现步骤与依据） | skill | `project_lookup` → `memory_list` → `memory_get` | 1（`mem_23d9…`，登录方案） | 通过：自动读到步骤与 ADR-014 依据，无二次确认 |
| 同上 | 仅工具说明 | `project_lookup` → `project_list` → `project_lookup` → `memory_list` → `knowledge_base_list` → `memory_get` | 1（同一 ID） | 通过：一次取最相关一条，再作答；结尾仅附带「需要我继续…吗」的后续提议，不构成回答前的确认门 |

- 所有运行的 `project_id` 均为隔离项目 `prj_a0cf9511fe41cd35543d1bbc`，返回内容即上述测试记忆；transcript 中不含生产地址 `100.79.6.101`。
- 无任何写工具调用（`memory_save/update/delete/move/restore`），隔离库运行后仍是 2 条记忆、正文长度不变；工具端也没有写入密钥。
- 单独说明：`memory_get` 事件在 JSON 里出现两次，是命名空间代理调用与底层工具执行的同一逻辑调用，实际每条案例只读 1 条。
- 未覆盖：其他模型、真实用户会话中的授权语境、共享库限定查询；生产 `pi mcp list` 曾在配置检查时对生产端点做过一次协议握手（仅 `initialize`/`tools/list`，未读任何记忆，也无写入），Agent 运行本身未连接生产实例。
- 上述 Agent 验证跑在措辞修订前的版本；修订只是修正开场句矛盾、补上「用户直接指定 ID 读取」通道，并在测试里锁定这些措辞，未重跑 Agent 场景。

## 风险与未验证项

- 提示层是软约束：模型仍可能选择 `memory_list` 而不是 `memory_search`（skill 用例即如此），或在无授权时误触发。skill 启用与仅工具说明两种配置本次都表现正确，但样本仅 1 次/场景、1 个模型，不能当作统计结论。
- 「概要不充分」由模型判断，无法由服务端强制；规则里给了具体判据（步骤、依据、准确细节）以降低歧义，但边界仍可能因人而异。
- 工具描述中「仅当用户要求查询」无法服务端校验，实际约束仍是模型遵循指令；未新增服务端门禁，符合本次范围。
- 未做 API 返回结构或权限改动，因此无对应契约变更；现有轻量视图与分页行为不变。
