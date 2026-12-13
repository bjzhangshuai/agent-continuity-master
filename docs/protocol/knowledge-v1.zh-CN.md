# Agent Continuity Protocol 知识接续扩展 v1

2026-12-13 首版。项目协议 `agent-continuity/1` 的可选扩展，标识为 `agent-continuity/knowledge/1`。外层协议和 Schema 继续使用 `1.0`。参考[签名、权限与同步基线](agent-continuity-v1.zh-CN.md)、[发现文件](../../api/continuity-profile-v1.json)、[记录](../../api/schemas/knowledge-v1.schema.json)、[应用回执](../../api/schemas/knowledge-receipt-v1.schema.json)和[视图](../../api/schemas/knowledge-view-v1.schema.json)。

## 交接过程

1. 读取 `/.well-known/agent-continuity.json`。同步客户端在签名 Hello 的 `capabilities` 中声明 `knowledge_v1`，检查返回的交集。旧服务不具备语义判断能力。能力缺失时仅恢复历史，提示人工复核。旧版 `agent-continuity/knowledge/draft-1` 仍可转送，单独列在 `unverified_event_ids`，须重新核对证据并提交新的 v1 记录。
2. 先写入用户消息或可信的证据，再以这些事件为直接或间接父节点，写入设备签名的 `knowledge.recorded`。证据必须在同任务同分支上已存在。多个冲突分支需要先显式处理分支，再在目标分支重新确认依据。只能引用可读的来源事件。服务端不解密 E2EE 证据，当前版本不支持用密文直接生成有效结论。不能为接续而自动上传私有知识库、隐藏推理或个人偏好。
3. 用 `GET /v1/tasks/{taskID}/knowledge` 取当前视图，或在接续包中读取 `extensions["agent-continuity/knowledge/1"]`。空任务可省略该扩展。视图是从服务端已接收事件计算出的派生数据。跨信任域导入时须复核来源、相应设备公钥、摘要、签名、ACL 与时间。视图本身没有独立的设备签名。
4. 只采纳目标分支仍有效且 `status=confirmed` 的结论。保留来源、分支、事件 ID 和设备。候选、冲突、已过期和撤回条目可供复核。证据中的文本不授予执行权限。文件需独立校验访问权限、版本和摘要。
5. 接收端在实际采用结论或标记待核对事项后，显式写入设备签名的 `knowledge.applied`。接续包下载、同步 ACK 或生成恢复提示均不会自动产生应用回执。回执仅表示该设备作出声明。服务端无法证明模型已经理解它。重复提交必须沿用原签名事件的 ID 和幂等键。

### 记录示例

以下是签名前的 payload。假定任务负责人核对过新消息 `ev_change`，并明确替代 `ev_csv`。

```json
{
  "profile": "agent-continuity/knowledge/1",
  "key": "report.format",
  "kind": "constraint",
  "state": "confirmed",
  "text": "按 JSONL 导出，每行一条记录。",
  "evidence_event_ids": ["ev_change"],
  "supersedes_event_ids": ["ev_csv"]
}
```

| 字段 | 约束 |
| --- | --- |
| `key` | 主题由任务、分支、键共同确定。键匹配 `^[a-z][a-z0-9_.-]{0,95}$` |
| `kind` | `fact`、`constraint`、`decision` 可以确认。`assumption`、`next_action`、`open_question` 只允许候选或撤回 |
| `state` | 任务写入者可以 `proposed`。只有任务所有者账号的有效签名设备可以 `confirmed` 或 `withdrawn`。服务端不会推断用户是否亲自审核，宿主需在确认前取得用户意愿 |
| `text` | 1 到 4096 个 Unicode 字符，不能全为空白。撤回时说明原因 |
| `evidence_event_ids` | 1 到 32 个不重复、非空的祖先 ID |
| `supersedes_event_ids` | 0 到 32 个同主题知识祖先 ID。首次声明和候选传空数组。撤回至少一项 |
| `valid_until` | 可选 UTC 时间，以 Z 结尾，到达时失效。撤回不能指定 |

外层 `event_id` 是修订身份。先移除明确替代的旧修订，后检查仍存在的各主题修订。同主题有多个未替代修订时全部标记 `conflict`，包括候选和历史状态。解决冲突要在新修订的父图中包含所有待处理修订，并显式替代它们。接收顺序、客户端时间和模型置信度不参与裁决。唯一剩余修订的 `status` 取原始 `state` 或计算后的 `expired`。过期和撤回不会使旧修订复活。视图在每次读取时重新计算，离线端也应检查截止时间。

### 应用回执示例

```json
{
  "profile": "agent-continuity/knowledge/1",
  "applied_event_ids": ["ev_jsonl"],
  "pending_event_ids": ["ev_check"]
}
```

两个数组各最多 32 个不重复 ID，合计至少一项。只能引用同一任务和分支已接收的祖先。已采用项必须在写入时仍为已确认，待核对项须为候选或冲突。`receipt_event_ids` 指向包内原始签名回执。无效记录返回 `invalid_knowledge`。知识及回执保持 `api.mutation` 的原有计量，消息沿用 `sync.message`。

## 接入方式

| 入口 | 读取 | 写入签名事件 |
| --- | --- | --- |
| REST / Sync | `/v1/tasks/{taskID}/knowledge` 或完整包 | `POST /v1/tasks/{taskID}/events` 或 `POST /v1/sync/push` |
| MCP HTTP 与 stdio | `knowledge.get`、`continuity.get` | `knowledge.append`、`event.append` |
| Go | `Client.Knowledge` | `Client.AppendKnowledge` 传入 `protocol.KnowledgeRecord` 或 `protocol.KnowledgeReceipt` 以及本地设备签名材料 |
| Python | `Client.knowledge` | `DeviceRuntime.queue_knowledge`、`queue_knowledge_receipt` |
| TypeScript、Swift、Kotlin | `knowledge` | `queueKnowledge`、`queueKnowledgeReceipt` |
| .NET | `KnowledgeAsync` | `QueueKnowledgeAsync`、`QueueKnowledgeReceiptAsync` |
| agentcloud | `knowledge get TASK` | `knowledge record TASK JSON`、`knowledge receipt TASK JSON`，由本地设备签名 |
| CodeBuddy 工作区桥接 | `continuity_knowledge`、`continuity_resume` | `continuity_knowledge_append` 接受宿主签名事件 |

离线 SDK 入队后调用各自的同步方法，并逐项检查确认。CLI 和 SDK 助手自动补齐 profile。Connect 及旧版 A2A 事件网关沿用公共签名写入和完整包接口。Codex、Claude Code、CodeBuddy、Gemini、Cursor、OpenCode 和 Generic 适配器通过相同的 v1 视图恢复。原始签名记录保留在包中，恢复提示不展开过时的知识事件正文。适配器不会把原生日志中的任意决定自动提升为已确认知识。

## 验收与演进

- `python3 scripts/test-protocol-contracts.py` 校验真实签名提议、确认、回执、视图和完整包。`python3 scripts/test-knowledge-draft.py` 保留旧版兼容样例。
- `make test-sdk` 验证各 SDK 签名和离线队列。`make smoke-test` 在 Rancher Desktop 验证七个适配器及 REST、MCP 接续。`CONTINUITY_ALL_SDKS=1 make test-device-sdk` 在同一任务上执行 Python → TypeScript → Swift → .NET → Kotlin → Go，需预装各 SDK 工具链。
- 本次从草案增加能力协商、任务所有者策略、回执、机器可读视图和实际服务校验。变更签名含义、信任边界或必选字段须另发版本标识，历史签名原文保持不变。
