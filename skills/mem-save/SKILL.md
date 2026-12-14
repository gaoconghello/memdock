---
name: mem-save
description: Save a user-requested memory to MemDock after explicit confirmation.
---

# mem-save

仅当用户明确要求保存某项内容时使用。普通开发任务中禁止调用。脚本会展示写入内容并要求交互终端输入 `y` 后执行。Secure 模式需在 `MEMDOCK_WRITE_SECRET` 中配置共享密钥；该密钥可读写所有项目，不存在独立审批或项目 ACL。

1. 提取用户指定的内容并拟定标题、正文和一两句概要（可选）；概要由 Agent 编写，服务端不调用模型生成。每条围绕一个主题，标题包含业务对象与事项，概要写结论，正文保留适用范围、依据和已核实的关键代码位置。标签尽量包含业务词与技术标识符。内容不明确时先询问，不要自行保存整个对话。
2. 可根据内容建议标签，调用 `scripts/mem-save.sh TITLE CONTENT [TAGS_CSV]`。需要写入概要时为该次调用设置 `MEMDOCK_SUMMARY`（不超过 500 字节）；未设置则不保存概要。需在交互终端输入 `y` 后写入。直接调用 MCP `memory_save` 时，可将概要作为可选 `summary` 参数传入。
3. “保存到 MemDock”默认保存为当前项目记忆。用户明确要求“保存到共享库”时，直接按下方共享库流程保存，跳过项目识别、创建和绑定，无需询问项目 ID。只有用户明确指定目标项目，例如“保存到 memdock 项目”，才按显式项目选择处理。
4. 报告服务返回结果。不要在日志或回复中输出访问凭据。

## 确定目标项目（仅项目记忆）

“保存到 MemDock”的含义与目录是否有 Git 无关。先确定用户的实际项目目录，再按以下顺序识别目标：

1. 用户明确指定目标项目时，单独按 ID 或用 `project_lookup` 的 `name` 精确查名称或别名，有歧义时请用户选择。不附当前仓库，不改变本地绑定。仅为该次脚本调用设置 `MEMDOCK_PROJECT_ID`。
2. 默认取任务实际目录的全部 Git Remote 和本地绑定。有 Git 时使用仓库根目录，无 Git 时使用当前目录的物理路径。绑定文件位于 `${XDG_CONFIG_HOME:-$HOME/.config}/memdock/projects/`，文件名为目录路径的 SHA-256 前 32 个十六进制字符，内容为项目 ID。
3. 逐个用去除凭据的 Remote 调用 `project_lookup`，有本地绑定时同时传 ID。全部解析到同一项目才可直接选中，冲突或多个 Remote 未能全部识别时请用户指定。没有 Remote 时验证绑定 ID。仅在单一新仓库无绑定且用户明确确认创建时才用 `project_resolve` 初始化。
4. 无绑定且没有 Git Remote 时，以当前项目目录的文件夹名作为新项目的默认名称。只检查该名称的同名候选；有同名候选时，由用户选择绑定已有项目或新建。用户确认前不得写入。

优先从实际项目目录运行保存脚本，由脚本展示目标并等待确认。直接调用 MCP 时也必须在客户端完成上述识别；如果无法确定项目目录或读取绑定所需的本地信息，先请用户明确目标，不能从 `project_list` 自行选中 `memdock`。需要新建时，在用户确认后调用 `project_resolve`，用返回的 `project_id` 调用 `memory_save`。无 Remote 时，用户选择或创建项目后，将 ID 保存到上述目录绑定文件，供后续保存使用。

Secure 模式下，脚本需要先有可查到的项目。首次新建可在用户确认后通过 `project_resolve` 创建，再按上述方式建立本地绑定。

## 保存到共享库

共享保存不传 `project_id`，不调用 `project_lookup` 或 `project_resolve`。以下范围参数只用于本次调用。

- 只说“保存到共享库”时，直接调用 `memory_save({"scope":"shared","title":"标题","content":"正文"})`，脚本设置 `MEMDOCK_SCOPE=shared`。服务端选择唯一共享库。没有库时报告未找到，存在多个库时用 `knowledge_base_list` 列出候选，请用户选择后改传库 ID。不要自动创建库或改存项目。
- 已给出共享库 ID 时，直接传 `knowledge_base_id`，脚本设置 `MEMDOCK_KNOWLEDGE_BASE_ID`，省略 `scope`。
- 给出具体库名时，调用 `knowledge_base_list` 或 `GET /api/v1/knowledge-bases`，按名称精确匹配后使用库 ID。重名或找不到时请用户确认目标。

用户要求同时保存为项目记忆和共享记忆时，分别确认、写入并报告两次结果。仅项目保存需要核实项目 ID，并且要取消设置 `MEMDOCK_SCOPE` 和 `MEMDOCK_KNOWLEDGE_BASE_ID`。若只有一次成功，指出已保存的目标以及失败的目标。
