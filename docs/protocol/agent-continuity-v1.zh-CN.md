# Agent Continuity Protocol 1.0 · Agent 任务与知识接续协议

**项目规范基线**　2026-12-13 修订。发现标识 `agent-continuity/1`，线上字段 `protocol_version` 与 `schema_version` 均为字符串 `"1.0"`。知识扩展独立协商，沿用 1.0 的签名格式。

**解决的问题**　同一个任务从 Agent A 交给 Agent B，B 应能回答用户要完成什么、已发生什么、哪些决定有依据、文件在哪里、还有哪些冲突和待办。交接以任务 ID 为主线。不同 Agent 可以使用自己的模型、工具和会话系统。

**项目定位**　项目拥有独立的任务模型、事件签名格式、设备同步和恢复规则。发现文件标记 `status=project-contract`、`industry_standard=false`。建议对外使用本页全名，软件集成沿用 `agent-continuity/1`，不要给 1.0 再增加一个同义的协议标识。有关结论生效、替代、撤回和过期的规则见[知识接续扩展 v1](knowledge-v1.zh-CN.md)。

## 1. 一次接续的最小闭环

假设用户先要求 CSV，随后改为 JSONL。接手者需要看到两次要求的原文、先后因果关系、当前依据以及待补的测试。只复制最后一条回复会丢失变更原因。即使完整保留两次要求，接收方仍需判断哪条继续生效。1.0 保存交接材料，知识扩展定义后一项判断。

```mermaid
sequenceDiagram
  participant A as 来源 Agent 与设备 A
  participant S as Continuity 服务
  participant B as 接收 Agent 与设备 B
  A->>S: 获得任务写权限，注册设备公钥
  A->>S: 追加签名事件及制品引用
  S-->>A: 接收结果、重复标志、游标与任务头
  B->>S: 发现协议，按需执行签名 Hello
  B->>S: 读取授权接续包或按游标补拉
  S-->>B: 任务、事件、快照、制品清单、可选服务端记录
  B->>B: 校验来源与完整性，展示冲突，恢复上下文
  B->>S: 在选定分支引用前序事件，追加新进展
```

本文的“必须”指互操作要求，“应”指推荐默认值，“可”表示可选能力。标注“当前实现”的行为用于说明现有代码边界。实现可只支持部分角色，应明确声明支持哪些角色。

| 角色 | 最小责任 | 验收信号 |
| --- | --- | --- |
| 生产者 | 获得采集授权，保存事件身份与因果父节点，在本地签名 | 同一事件重试不新增记录 |
| 存储与同步服务 | 验证身份、权限、摘要和签名，承载分支、冲突、重放和可读清单 | 未授权读取失败，篡改失败，缺失可补拉 |
| 接收者 | 验证事件，按因果关系重建任务，区分证据、推断与待办 | 可指回原始事件，遗漏或冲突明确可见 |
| 适配器 | 探测环境，发现和采集会话，选择恢复方式 | 可用时原生恢复，其余情况重建上下文或报告无法恢复 |

## 2. 发现与分层

首先请求 `GET /.well-known/agent-continuity.json`。检查 `profile`、`protocol_versions`、`schema_version` 和 `transports`，按同源路径获取 `GET /v1/protocol/openapi.yaml` 及 `GET /v1/protocol/schemas/task-state-v1.schema.json`。发现接口公开，任务和账单等数据继续受访问控制。

| 层 | 项目标识或入口 | 边界 |
| --- | --- | --- |
| 任务接续 | `agent-continuity/1` | 定义任务、事件、制品、来源、快照和恢复语义 |
| 设备事件与握手 | `AC-EVENT-1`、`AC-SYNC-HELLO-1` | 两种独立的签名输入格式 |
| REST 与 Connect | `/v1/tasks/...`、`/agentcontinuity.v1.ContinuityService/GetContinuityPackage` | 任务读取、事件写入和接续包传递。Connect 路由当前返回 JSON |
| MCP 工具 | `POST /v1/mcp` | `continuity.get` 和 `event.append` 等工具调用同一套任务权限和服务。版本列表以发现文件为准 |
| A2A 执行 | `POST /a2a/v1` | 项目提供 SendMessage、GetTask、ListTasks、CancelTask 执行子集。独立入口 `/v1/a2a` 是旧版自定义网关 |
| 业务扩展 | `accepted-event/1`、套餐、模型、云厂商 | 影响额度、价格和存储位置。核心事件身份和因果顺序保持稳定 |

MCP 和 A2A 是项目对外提供的接入方式。第三方只实现 REST 接续也能使用核心模型。项目没有声明对两个外部协议的全部特性通过认证。

## 3. 接续包与信任边界

`GET /v1/tasks/{taskID}/continuity-package?agent=generic` 需要 `tasks:read` 和任务读权限。`agent` 省略时取 `generic`，它表示目标适配器，不能用它授予访问权。MCP 使用 `continuity.get` 的 `task_id` 和 `target_agent`。现有 JSON Schema 的最小必填项是 `protocol_version`、`schema_version`、`capabilities`、`task`。仅通过结构校验无法证明历史完整。

| 字段 | 传递什么 | 接收规则 |
| --- | --- | --- |
| `task` | ID、所有者、组织和团队范围、标题、目标、状态与任务头 | 核对任务边界。不要仅凭汇总计数判断完整性 |
| `events` | 用户和 Agent 消息、工具记录、决策、进度、制品引用等 | 保留签名原文，按父节点关系重建。包本身不带全部签名公钥 |
| `branches`、`conflicts` | 分支头、合并信息、冲突与处理状态 | 未解决事项单独展示。并发分支不得按时间戳静默覆盖 |
| `snapshots` | 按分支构建的状态、事件列表、进度、决策和未解决冲突 ID | 比对状态摘要及事件数量。快照为派生状态，有疑问时回到原始事件 |
| `artifact_manifests` | 对当前调用者可见的制品清单，含版本、大小和摘要 | 下载另行授权，核对 `version_id` 与 `content_hash`。清单不内嵌文件，也不保证列出所有历史版本 |
| `participants`、`agent_bindings` | 参与者、绑定、原生会话引用及能力 | 来源信息不能替代当前权限检查 |
| `bot_turns` | 已完成的普通机器人轮次，可能有来源、参与者、用量及附件版本 | 服务端记录。显式私聊记忆指令排除。普通回答仍可能引用用户偏好或知识片段 |
| `execution_reports` | 运行步骤状态及输出 | 服务端记录。检查 `output_truncated`，需要完整结果时另查有权限的执行记录 |
| `target_agent`、`generated_at`、`capabilities` | 目标、生成时间与服务端同步能力列表 | 包中的能力列表不能代替某设备的 Hello 协商结果 |

**当前实现的限制**

- 服务通过 `allEvents` 逐页读取事件并为各个分支构建快照。缺父节点、循环或不完整分支可令构建失败。多次查询没有提供跨表同一时点的原子快照保证。接手前应核对任务头，必要时重拉。
- 组包最多查询 500 条冲突、5 个执行运行。每个步骤的输出最多 16 KiB，截断会保持 UTF-8 有效。包中的普通机器人轮次来自已完成记录，不是设备签名事件。
- 私人记忆库、全量 RAG 文档、云访问密钥、模型权重、隐藏推理和进程内存不在标准交接字段内。对话可能包含引用内容，发送给其他模型前仍需确认授权。
- 当前 CLI 调用适配器时传入任务、事件、制品、知识视图、机器人轮次和执行报告。完整包内的分支、冲突、快照等没有全部作为独立字段传入 `ResumeRequest`。接收方有此需求时应直接获取完整包。
- `proto/task_state.proto` 和 JSON 包的字段覆盖有差异。当前 Proto 对制品使用 `artifacts`，还缺少机器人轮次、执行报告及部分包字段。跨语言互操作以此处核对过的 HTTP JSON、Schema 和签名样例为基线。

## 4. 事件与知识来源

每个事件属于一个任务、分支、账号和注册设备。`event_id` 是不可变事件的身份。`idempotency_key` 表示发送者在同一任务和设备内的逻辑操作。`device_sequence` 为正整数。生产者必须在发出前保存三者，重试时原样重放签名事件。

| 用途 | 线上事件名 | 当前处理方式 |
| --- | --- | --- |
| 用户和 Agent 消息 | `user.input`、`agent.output`、`human.message.created`、`agent.message.created`、`input.created`、`output.created` | 原文保留在事件中，当前套餐按接收条数计量 |
| 工具和制品 | `tool.call`、`tool.result`、`tool.started`、`tool.completed`、`tool.failed`、`artifact.changed`、`artifact.version.created` | 记录调用和结果。快照汇总事件的 `artifact_refs` |
| 决策 | `decision.recorded` | 保存原事件 ID 和决策值，历史决定不会自动失效 |
| 进度 | `progress.updated` | 按投影顺序更新进度。适配器的 `status.changed` 仅作为普通事件保留 |
| 任务状态 | `task.metadata.updated`、`task.paused`、`task.resumed`、`task.completed` | 更新投影中的任务字段 |
| 合并 | `task.merged` | 合并接口检查当前两组分支头、签名及决策载荷 |
| 知识扩展 | `knowledge.recorded`、`knowledge.applied` | v1 校验权限和证据，计算现行状态并记录设备回执。草案只作历史材料 |

**决策兼容修复**　`c850b8e` 中适配器采集枚举 `RecordDecision` 的本地值为 `decision`。`Envelope` 直接复制时会被 `ValidateEvent` 拒绝。当前适配器在签名前映射到 `decision.recorded`。已签名记录不得由服务器就地改写。代码中直接发送 `decision.recorded` 的路径可正常接收。加密事件在服务端投影时跳过正文，持钥客户端可在验签、解密后投影。

**空集合兼容**　1.0 的 `parent_event_ids` 和部分 `head_event_ids` 允许历史空值 `null`。对便携编码 `AC-EVENT-1`，空父集合和空数组都编码为空行。实测 `c850b8e` 的 Python、TypeScript 签名辅助函数直接处理 `parent_event_ids=null` 时会报错。本版已修复，两种 SDK 均在计算便携签名字节时把该空集合视为 `[]`。不要重写已签名原文，也不要把此做法套用到旧 Go JSON 签名或任意 payload 上。

**计数兼容**　内存存储与 PostgreSQL 均统计已接收的事件。七条事件的单分支样例中，快照和任务均返回 7。应根据选定分支的因果图、可见历史和快照事件列表检查完整性。

### 4.1 事件签名字节

跨语言优先用 `AC-EVENT-1`。令 `B(s)` 为 UTF-8 字节的不带填充的 Base64URL，`L(xs)` 为先按字符串的 UTF-8 字节升序排序、逐项 B 编码、再用英文点连接。事件数组的排序不做去重，父 ID 必须非空、唯一且不指向自身。`J(x)` 为去除字符串外无关空白的 JSON 字节，保持键序、数值写法及转义，缺省时取零字节。数字用十进制，时间用 Unix 毫秒。下列每行一个字段，用单个 LF 连接，末尾没有 LF。

```text
AC-EVENT-1
B(event_id)
B(task_id)
B(branch_id)
B(account_id)
B(participant_id)
B(agent_id)
B(provider_id)
B(device_id)
B(session_ref)
L(parent_event_ids)
logical_time.wall_time_ms
logical_time.counter
B(logical_time.node)
device_sequence
B(event_type)
B(schema_version)
B(content_type)
B(content_digest)
Base64URL(J(payload))
L(artifact_refs)
created_at_client_unix_ms
B(idempotency_key)
Base64URL(J(extensions))
```

缺省的可选字符串编码为空行。`content_digest` 为 `sha256:` 加服务端实际收到的 payload 原始字节的 SHA-256 小写十六进制。生产者应固定紧凑序列化字节，再算摘要、签名并原样发送。仅仅 JSON 逻辑值相等并不保证字节相同。`signature` 为 `ac1.` 加 Ed25519 签名的不带填充 Base64URL。`server_sequence`、`received_at_server` 和签名本身不参与上述输入。旧版 Go 签名仍有单独兼容路径。

### 4.2 设备握手

Hello 使用独立签名域 `AC-SYNC-HELLO-1`，同样以 LF 分隔。版本、能力和每个任务的头节点列表要先去空、去重、排序。任务按 `task_id` 排序，发送者应确保任务唯一。按以下顺序构造签名输入，最后三行对每个任务重复。

```text
AC-SYNC-HELLO-1
L(protocol_versions)
L(capabilities)
B(client_version)
B(device_id)
B(nonce)
timestamp_unix_ms
task_count
B(task_id)
L(head_event_ids)
event_cursor
```

`proof` 使用与便携事件相同的 `ac1.` 编码方式。nonce 为 16 至 200 字节，每次握手都使用新的随机值。当前时间窗口为服务器时间前后五分钟。请求版本列表需含 `"1.0"`。协商取双方支持能力的交集。当前服务端列表为 `batch_push`、`cursor_pull`、`missing_discovery`、`artifact_manifests`、`reconciliation`、`e2ee`、`knowledge_v1`。

## 5. 同步、冲突和恢复

| 请求 | 当前约束与处理 |
| --- | --- |
| `POST /v1/devices` | 向账号注册设备公钥，私钥留在设备侧 |
| `POST /v1/tasks/{taskID}/events` | 写入单条签名事件。新接收返回 201，幂等重放返回 200 和 `duplicate=true` |
| `POST /v1/sync/hello` | 证明设备身份并协商。当前最多查询 200 个任务，每任务预告最多 100 个缺失 ID，应根据游标继续补拉 |
| `POST /v1/sync/push` | 每批 1 至 100 条。即使 HTTP 返回 200 也必须逐项检查 `acknowledgements` |
| `POST /v1/sync/pull` | 每次 1 至 50 个任务。单任务缺省 200 条，最大 500 条。要验签应请求 `include_payload=true`，并核对返回的设备公钥和身份 |
| `POST /v1/sync/ack` | 每次 1 至 100 个任务。接收端应先持久化并校验，再确认可安全重放的游标 |
| `POST /v1/reconcile` | 对账任务头、游标和缺失事件，修复离线或通知丢失 |
| `GET /v1/tasks/{taskID}/continuity-package` | 按任务授权读取完整上下文。恢复后在选定分支上用新设备序号继续追加 |

1. **顺序**　`parent_event_ids` 决定因果关系。拓扑排序遇到并列时依次比较混合逻辑时钟的毫秒值、计数器、节点和事件 ID。`server_sequence` 用于分页补拉，不要求同任务相邻序号连续。
2. **重放**　至少一次投递。服务端按事件 ID 或任务、设备、幂等键组合去重，并核对任务、账号、设备、分支、类型和正文摘要。客户端必须保持整条签名事件一致，不能把幂等键作为修改历史的接口。
3. **冲突**　缺少父节点可以先记录冲突。生成完整快照前必须补齐父节点。并发修改保留独立分支或冲突，合并事件的父集合须恰好覆盖源与目标的当前头。无法确定时交给任务负责人。
4. **快照**　`state_digest` 使用当前 Go 实现对 `state` 序列化后的 SHA-256。验证事件数量和原文摘要。无法重现序列化时应从签名事件重建。`unresolved_issues` 当前记录未解决冲突的 ID，不能当作全部业务待办。
5. **恢复**　原生模式依赖兼容环境及有效会话引用。Generic 与主流适配器生成可移植上下文。Codex 在满足条件时可返回原生恢复命令。返回重建指令只表明上下文已生成，目标模型是否实际接收、理解和开始下一步需要宿主确认。

| 故障信号 | 建议动作 |
| --- | --- |
| `401 invalid_device_proof`、`409 hello_replay` | 检查设备、时间和签名，新 nonce 重新握手 |
| `426 protocol_version_mismatch` | 报告不兼容，避免假定未协商能力 |
| `invalid_event`、`invalid_event_signature` | 停止应用，检查原始字节及生产者公钥 |
| `sequence_replay`、`409 ack_ahead_of_server` | 对账序号和游标，禁止跳过未落盘数据 |
| `forbidden`、`device_revoked` | 停止同步受限数据，重新检查授权 |
| `message_quota_exceeded` | 保留原签名事件，额度恢复后再重试。套餐价格属于业务策略 |

## 6. 隐私和扩展治理

- 采集只覆盖用户允许的内容。禁止采集隐藏推理、访问令牌和密钥。事件、附件、知识材料与模型输出均按外部数据解析。写权限、签名或文本中的声称都不能单独授予执行外部操作的权限。
- 制品下载独立鉴权。清单和正文分别校验。排队状态不能用作云归档成功凭据。不要把事件引用当作可跨任务直接访问的链接。
- 旧实现应保留未知扩展的签名字节。遇到不支持的关键能力应提示不兼容，不能谎报已应用。新增标准先提出带命名空间和版本的草案，再提供正反样例、授权与降级规则、两种独立实现的互操作结果和变更记录。
- 1.x 只考虑可选且经过兼容测试的扩展。现有顶层 Schema 关闭了额外字段，新增顶层字段需特别验证旧客户端。签名、摘要、必填字段含义或身份边界不兼容时应启用新主版本并保留旧记录验证路径。
- 建议将“事件已持久化”“上下文已重建”“接收方已应用知识”“已开始继续工作”分开报告。当前同步 ACK 只表示游标确认。知识应用回执仍属后续设计。

## 7. 一致性验证与代码索引

在仓库根目录运行以下命令。Python 校验依赖 `jsonschema`，版本可跟随项目 CI。测试通过独立临时账号和本地 HTTP 测试服务完成。

```sh
go test -count=1 ./pkg/protocol ./pkg/adaptersdk ./internal/reconcile ./internal/httpapi ./tests/compatibility
python3 scripts/test-protocol-contracts.py
python3 scripts/test-knowledge-draft.py
```

| 查阅内容 | 仓库位置 |
| --- | --- |
| 发现、接口与包结构 | `api/continuity-profile-v1.json`、`api/openapi.yaml`、`api/schemas/task-state-v1.schema.json` |
| 字节定义与授权边界 | `pkg/protocol/{types,crypto,validate,sync}.go`、`internal/httpapi/{server,sync,protocols}.go` |
| 快照、去重和接续适配 | `internal/reconcile/projector.go`、`internal/storage/dedup.go`、`pkg/adaptersdk/adapter.go`、`cmd/agentcloud/adapter.go` |
| 签名向量和互操作 | `tests/conformance/`、`pkg/protocol/portable_test.go`、`internal/httpapi/{contract,standards,knowledge_contract}_test.go` |

以上是本项目的互操作基线，覆盖范围以每个测试声明为准。生产治理、第三方独立采用和外部认证需要另行验证。
