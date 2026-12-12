# 机器人工作台与渠道接入

## 在本机跑通第一轮

开发环境使用内置模型和模拟付款。打开现有控制台，先在工作区创建个人任务，然后进入“机器人”页。需要临时访问本地 k3s 时运行下面的命令，再访问 [本机入口](http://127.0.0.1:18080/)。

```sh
kubectl --context rancher-desktop -n agent-continuity-dev port-forward svc/agent-continuity 18080:8080
```

1. 在任务下新建机器人，填入唯一标识 `buddy-1`，角色选“情感陪伴”，模型填 `basic`，渠道选 API，勾选私聊记忆和任务知识库。保存草稿后可以继续编辑。发布后占用一个名额。
2. 在“我的私聊记忆”填写偏好，或发出 `/prefer 使用中文并简短回复`。在知识库中加入标题“服务时间”、正文“松柏项目每周一上午维护。”。发送“松柏项目什么时候维护？”，查看来源和模型用量。演示模型仅回显问题、命中片段和记忆读取标记，无法评估陪伴或专业回答的质量。
3. 在“个人套餐与账单”开通计费账户，购买“专业领域机器人”，在本地模拟成功。回到工作台刷新。组织任务由有权操作的租户管理员配置，使用组织套餐。集团代付时权益归消费组织。
4. 在同一任务先发布一个勾选群聊的领域专家 `db-review`，填写领域和模型 `specialist`。再发布群聊机器人 `host-1`，在协作成员栏填 `db-review`。向主持人发问，查看两次调用和一次最终回复。解除协作引用后才能下架成员。
5. 回到私聊机器人清空记忆，按需下架或删除配置。下架保留配置并释放该机器人名额。删除配置不会清除原有对话、记忆、知识库或制品，复用标识前应先处理原有数据。

## 管理接口与数据范围

工作台的管理操作需要任务所有者身份和写权限，组织任务还需要组织 owner 或 admin。使用现有认证方式，写操作先读取当前版本，携带 `version` 更新，冲突返回 409。已发布的 API 机器人使用轮次接口。社交回调只接受预先绑定的目标。每个房间使用独立任务，任务读者能够读取已完成的普通轮次。

| 相对于 `/v1/tasks/{taskID}` 的路径 | 操作 |
| --- | --- |
| `GET /bot-studio` | 本任务配置、注册的模型和可选渠道、共享名额与当前套餐使用量 |
| `PUT /bot-studio` | `{"version":0,"profile":{"id":"buddy-1","name":"倾听","role":"companion","models":["basic"],"memory":true,"knowledge":true,"published":true}}`。删除时传当前版本、`"delete":true` 和只含 id 的 profile |
| `GET /bot-knowledge?q=松柏` | 查询最多五条命中，省略 q 时返回文档和版本 |
| `PUT /bot-knowledge` | `{"version":0,"documents":[{"id":"hours","title":"服务时间","text":"松柏每周一维护"}]}`。全量替换，空列表删除文档 |
| `GET /bots/{botID}/memory` 和 `PUT /bots/{botID}/memory` | 当前账号的私聊记忆。提交 `{"version":1}` 以清空版本为 1 的记录 |
| `POST /bots/{botID}/messages` | `{"text":"分析附件","attachments":[{"artifact_id":"doc1","version_id":"v1"}]}`。附件可省略。设置稳定的 `Idempotency-Key`，202 返回轮次 ID |
| `GET /bot-turns/{turnID}` | 查询状态、回复、命中文档、成员和各次模型用量。终态为 `completed`、`failed` 或 `delivery_unknown` |

私聊记忆按任务、机器人和发送者隔离。`/name`、`/prefer`、`/mood` 和 `/remember` 后接空格与文本，分别设置称呼、偏好、当前心情和长期备注。每次设置覆盖对应字段。`/forget` 清空结构化记忆。请先在机器人配置中启用私聊记忆。群聊禁用此功能。指令作为待处理数据短暂入队，领取时去除指令原文，已处理的记忆指令不进入续接包。普通对话、已发答案和备份仍适用原有留存规则。聊天指令也使用回复额度，工作台保存或清空自己的记忆不消耗回复次数。

知识库支持 UTF-8 文本、Markdown、CSV 和 JSON。每份正文上限 256 KiB，每任务最多 64 份、合计 1 MiB。按 480 字符分块、重叠 60 字符，使用本地 TF-IDF 稀疏向量和余弦相似度，支持中文词片与英文词。回答可引用前四个相关片段。没有外置向量数据库或语义嵌入服务。打开检索后，相关内容可发给所选模型及参与协作的模型，并可能出现在群聊和历史中。只上传已获授权、能向该任务及目标房间披露的材料。

## 发布和计费

复制 [套餐模板](../deploy/examples/plans-values.yaml) 并为每次价格或权益变更指定新版本。开发目录为 `demo-v2`。单独购买下列演示包时，表中数字含免费基数。费用与限额均为可调整示例。

| 档位 | 回复/日 | 可发布机器人 | 群名额 | Token/日 | 模型成本预算/日 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 免费 | 3 | 1 | 0 | 30,000 | ¥0.10 |
| 群聊与陪伴 | 100 | 5 | 3 | 530,000 | ¥3.10 |
| 专业领域机器人 | 500 | 20 | 10 | 3,030,000 | ¥30.10 |

- `bot-slots`、`group-slots`、`bot-tokens`、`bot-budget` 可分别增加 5 个机器人、10 个群、每日 100 万 Token 和每日 10 元成本预算。群包同时打开群聊权限。账号或组织共享权益，每日北京时间 08:00 切换。
- 工作台按已发布的配置计算名额。同一任务的多个群机器人共用一个群名额。草稿不占名额。目录用同一计费范围的版本号串行化并发发布，降级后按目录顺序限制超额使用。为兼容已有部署，静态 API 绑定和非托管渠道受回复、角色、群聊、模型及预算限制，独立于工作台发布名额。正式按名额售卖时移除非必要静态绑定，社交渠道设置 `managed: true`。
- 群聊可选择最多 4 个同任务的已发布群聊成员，成员不得再配置下级。成员依次提供意见，由主持人合并后对外回复一次。每次成功的模型调用分别计量。模型调用前预占预算，成功后按返回用量结算，缺失用量时估算并标记 `estimated`。实际用量可能高于预估，后续调用受剩余额度限制。`daily_cost_micros` 的 1,000,000 单位代表 1 元人民币。
- 采用预付套餐和加购包。付款确认、过期、退款和租户代付沿用原账单流程。`bot.tokens`、`bot.cost_micros` 和 `bot.reply` 按套餐内用量记录，不另生成重复扣款。模型成本按配置的输入、输出单价换算，正式对账以厂商账单为准。模型失败退还回复名额，已经完成的协作调用仍计成本。对外投递不确定时保留使用量并停止自动重发，运营人员需在渠道侧核验。

## 接入模型和多模态

从 [模型与渠道配置](../deploy/examples/bots.example.json) 复制需要的部分，删去不用的渠道或模型。使用独立真实环境账单配置。设置 `allow_live=true`、`studio_enabled=true`，关闭 Helm 的 `bots.demoEnabled`。通过 `bots.existingSecret` 提供 `config.json` 和相应凭据文件，API 只读挂载到 `/run/bots`。变更配置后更新 `secretRevision` 并滚动升级。将示例中的占位地址、别名、任务与单价替换为实际配置。对所有 API 副本应用同一目录、相同的凭据和数据库迁移 017、018。

| 模型驱动 | 端点与输入 |
| --- | --- |
| `openai` | Chat Completions 兼容的完整 HTTPS 地址。文本、图像、PDF、WAV 及 MP3，按实际模型支持填写 `media` |
| `anthropic` | Messages 格式完整地址。文本、图像和 PDF |
| `gemini` | 含模型名称和 `:generateContent` 的完整地址。文本、图像、音频、视频和 PDF |

运营方注册模型别名、`name`、`url`、`token_file`、领域关键词 `domains`、媒体类型 `media` 和每千 Token 的输入输出成本 `input_micros_per_1k`、`output_micros_per_1k`。要在正式套餐中授权别名，将它加入 `bot_models`。租户最多选 5 个模型，先过滤套餐和媒体能力，再优先匹配领域关键词和较低预估成本，同条件保持配置顺序。不可用时尝试剩余候选。不要将凭据写入 URL 或浏览器。调用可能把输入、相关最近对话、记忆和知识片段传给备选厂商。

工作台一次可选择一个附件。Go、Python、TypeScript、Swift、Kotlin 和 .NET SDK 的消息接口支持最多 4 个同任务、同所有者的制品版本，合计上限 8 MiB。文本附件另限 32,000 字节。服务端读取上传内容并检查长度、版本与摘要。制品仍适用云空间、带宽及归档策略。社交平台的临时附件按下表单独处理。输出为文字，不提供音视频生成。

## 配置社交渠道

将公开 HTTPS 回调设置为 `/v1/bots/{绑定别名}/webhook`。每个绑定指定 `owner`、`task` 和 `room`。工作台发布时选择这个渠道，用不同于绑定别名的机器人标识。启用 `managed` 后须先发布才会处理普通消息。群聊还需 `group=true` 和 `mention`，须明确提及、收到平台的提及事件或使用规定的斜杠命令。入口保留原始请求体、查询串及签名头，回调体上限 128 KiB。禁止在访问日志中记录凭据、完整查询串或消息正文。

下表描述本项目适配器处理的范围。`secret_file` 存放验证材料，`token_file` 存放出站令牌，Discord 除外。普通凭据文件为单行且至少 16 字节。短期令牌及 Teams JWKS 由运营侧更新，应用目前没有自动 OAuth 续期。按渠道开放 HTTPS 出站并确保时钟同步。

| 渠道 | 绑定与验证 |
| --- | --- |
| [Telegram](https://core.telegram.org/bots/api#setwebhook) | 聊天 ID，Webhook secret 与 Bot Token。群聊用 `@example_bot`，附件提及放在说明文字中 |
| [Slack](https://docs.slack.dev/apis/events-api/) | Workspace `team`、频道或私聊 ID、签名密钥及 Bot Token。群聊接收 `app_mention`，例如 `<@U_EXAMPLE>` |
| 微信公众号 `wechat` | AppID、OpenID、回调 Token、`aes_file` 和客服接口 access token。加密 XML 文本私聊，仅限公众号 |
| 企业微信 `wecom` | 企业 ID、成员账号、`agent_id`、回调 Token、`aes_file` 和应用 access token。加密 XML 文本私聊 |
| [QQ](https://github.com/tencent-connect/botgo) | 机器人 AppID、Secret、Access Token。接收 C2C 或群内提及，固定用户或群 OpenID |
| 钉钉 `dingtalk` | 企业机器人 robotCode、签名密钥、应用访问令牌。绑定员工 ID 或 openConversationId |
| 飞书 `feishu` | 应用 ID、chat_id、Encrypt Key、`verify_file` 和租户访问令牌。接收 `im.message.receive_v1` 文本，群聊按配置标记过滤 |
| [Discord](https://docs.discord.com/developers/interactions/receiving-and-responding) | 应用 ID、频道 ID、十六进制签名公钥。先注册带一个字符串参数的命令，如 `/ask`。`token_file` 为本地高熵密钥，用于加密临时交互令牌。异步编辑原始回复 |
| [LINE](https://developers.line.biz/en/docs/messaging-api/verify-webhook-signature/) | destination、用户或群 ID、Channel Secret 和 Channel Access Token。回复使用 push 权限 |
| WhatsApp `whatsapp` | Phone Number ID、用户号码、Meta App Secret、`verify_file` 及访问令牌。设置账号可用的 `graph_version`，文本私聊 |
| Facebook Messenger `messenger` | Page ID、用户 PSID、Meta App Secret、`verify_file` 及 Page Token。设置 `graph_version`，文本私聊 |
| [Microsoft Teams](https://learn.microsoft.com/en-us/azure/bot-service/rest-api/bot-framework-rest-connector-authentication?view=azure-bot-service-4.0) | Bot App ID、租户 ID、会话 ID、固定区域 `service_url`、Bot Framework 签名 JWKS 和访问令牌。检查 JWT、接收人及服务地址，仅支持配置的公共云主机 |

`receive_media` 默认关闭。启用后，[Telegram 文件](https://core.telegram.org/bots/api#getfile) 和 [LINE 私聊内容](https://developers.line.biz/en/reference/messaging-api/#get-content) 可临时下载一份受支持的附件，限 8 MiB。只用平台提供的文件标识访问固定主机，禁止跳转，不自动写入云端制品。其余渠道当前处理文字。需要保留原件和跨 Agent 续接时，请通过制品接口上传并发送版本引用。

## 上线前核对

本地验证覆盖模拟支付、模拟模型、平台签名样例、请求与响应格式，以及 PostgreSQL、NATS 和 MinIO 的实际链路。生产上线仍需为每个应用单独开通权限、配置 HTTPS 入口和回调、验证真实群提及和去重、令牌轮换、模型能力、计量与渠道回执。先在获授权的测试房间验收，确认实际模型效果、隐私与价格后再开放。
