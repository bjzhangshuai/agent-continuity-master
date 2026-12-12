# 同步、制品、带宽与机器人套餐

## 本地使用

Rancher Desktop 开发环境使用模拟支付、模拟模型和独立的 MinIO。现有 API 进程处理套餐、支付和机器人队列。PostgreSQL 存放账单、任务、每日用量、预付余额和队列。启用异步归档时保留 NATS JetStream、归档 Worker 和对象存储。SDK、守护进程及插件随客户端分发。没有额外的套餐服务器、机器人 Deployment 或每日重置 CronJob。

在仓库根目录运行 `make deploy-dev` 可按现有流程构建并部署至本机。已经部署后，只需按需打开本机转发。

```sh
kubectl --context rancher-desktop -n agent-continuity-dev port-forward svc/agent-continuity 18080:8080
```

访问 `http://127.0.0.1:18080/`，使用现有账号或工作区凭据登录。进入“个人套餐与账单”，开通个人计费账户后选择套餐，生成账单并创建付费链接。在开发环境选择“模拟付款成功”，查看额度和到期时间。组织在租户账单页操作。组织 owner 和 billing 可下单，admin 可读。父组织必须先接受代付授权，才能承担付款责任。权益发给消费组织，由该组织的任务共享。

## 计量规则

| 项目 | 默认免费额度 | 开发环境示例 | 扣减方式 |
| --- | --- | --- | --- |
| 消息同步 | 10 条/日 | 100、1,000 条/日，或按条预付 | 一条用户输入、一次助手输出各计一条。先使用当日额度，再按到期时间从早到晚使用预付条数 |
| 云端制品 | 64 MiB | 额外 10、100 GiB | 按不可变版本的逻辑字节计量，包含等待归档的版本。确认删除归档后释放 |
| 传输带宽 | 512 KiB/s | 5、20 MiB/s | 按任务所属范围共享，上传和下载合计，取有效套餐中的最高档 |
| 机器人 | 3 次回复/日 | 群聊与陪伴 100 次/日，专家 500 次/日 | 所有绑定共享额度。还会校验角色、模型别名及群聊权限 |
| 工作台 | 1 个机器人、0 个群 | 群聊与陪伴共 5 个机器人、3 个群，专家共 20 个机器人、10 个群 | 按发布配置与群任务数占用 |
| 模型 | 30,000 Token/日，¥0.10 预算/日 | 可加购 100 万 Token/日或 ¥10 预算/日 | 按各次调用预占、结算，模型单价由注册表配置 |

- 以上为内置演示规则。每天 UTC 00:00（北京时间 08:00）按服务端日期切换。个人任务按所属账号共享，组织任务按组织共享。更换设备、Agent、任务、计费账户或计费币种不会新增免费额度。
- 同步按已接收的签名事件类型计数，支持 `human.message.created`、`agent.message.created`、`input.created`、`output.created`、`user.input`、`agent.output`。相同事件重放、失败回滚、拉取和握手不重复扣条数。其他事件沿用 `api.mutation`。客户端应为每条消息创建独立事件。机器人轮次单独计 `bot.reply`，续接时通过 `bot_turns` 传递。
- 每日额度及容量在有效期内累加，角色、模型取并集。重复购买会同时生效，不会顺延。预付包只配置 `message_credits`，可以购买多份。套餐从回执确认时间生效，按 `days` 到期，不自动续费。普通计费账户的 `plan` 标签不会直接开通权益。
- 套餐订单固化服务端定价和权益。创建账单、创建支付单、客户端跳转都不会发放权益。通过原有支付回调或查单确认付款，校验币种、金额、环境及交易流水。套餐仅可申请全额退款，申请时暂停，驳回或明确失败时恢复原有效期和剩余条数，成功后收回。原有按量账单仍可部分退款。
- `sync.message` 和 `bot.reply` 在用量账单按已包含展示。迁移后创建的制品归档从存储保留时长计费中扣除。旧归档按原规则计费。上传字节、归档写入和回源流量是独立计量项，按现有价格表计算。若销售全包产品，应把相应费率显式设为 0。
- 降级超容只限制新增写入，原制品仍可读取并继续遵守留存和法律保留策略。限速适用于事件同步、事件历史、对账补拉、续接包及制品传输。JSON 按序列化内容大小推迟处理或响应，二进制流分段限速。云厂商后台复制、HTTP 头和控制面接口不在范围内。大文件建议使用可恢复分块上传，按大小和最低带宽调整客户端超时。

## 配置套餐与云存储

1. 复制 [Helm 套餐示例](../deploy/examples/plans-values.yaml)，按业务修改 `plans.catalog`。每次调价或调整权益都更新 `version`。`prices_minor` 为各币种最小单位的正整数，`free` 是基础值，`offers[].benefits` 为增量，带宽为目标值。示例含单条、独立档位及组合包。生产价格必须由运营方确认。
2. Helm 把目录写入 API 的 `CONTINUITY_PLAN_CONFIG`。非 Helm 场景也可将 `plans.catalog` 对应的 JSON 写入 `CONTINUITY_PLAN_CONFIG_FILE`。同一数据库的所有 API 副本应使用相同目录及计费环境。数据库迁移 `017_plans` 建立额度与权益表并统计存量制品，沿用现有迁移流程。升级前按原项目流程备份数据库。
3. 使用已有的 `payments.existingSecret` 提供 `config.json` 和 `price-book.json`。正式价格表使用 `test_mode=false`。正式环境无目录时仅有免费权益。仅展示有匹配币种、支付环境及可用通道的商品。模拟回执不能激活正式权益。维持测试、生产数据库和对象存储隔离。
4. 使用 [云存储配置示例](../deploy/examples/archive-clouds.example.json) 配置 AWS S3、阿里云 OSS、腾讯云 COS、Azure Blob 或自建 S3，参见[归档部署](archive-production.md)。存储套餐授予容量，具体目标沿用服务端路由。同一版本由事务发件箱和归档 Worker 完成持久化，`storage-jobs` 结果为 `stored` 后才算归档成功。也支持原有 S3 直存模式。纯本地、未启用归档时隐藏云空间商品。
5. Helm 使用环境文件及自定义覆盖文件，例如 `-f deploy/environments/production/values.yaml -f my-plans-values.yaml`。先运行既有预检和模板测试，使用正式环境自己的仓库、镜像、域名及密钥。开发版内置镜像标签和演示价格不适用于生产。

## 机器人渠道与模型

从[机器人工作台指南](bot-studio.zh-CN.md)开始，可查看完整的 12 个渠道接入方式、三类模型协议、任务知识库、私聊记忆、群内协作、附件和各档套餐。数据库迁移 `018_bot_budget` 为每日用量增加模型 Token 和成本预算。`bot_slots` 和 `group_slots` 限制发布名额，`daily_tokens` 和 `daily_cost_micros` 限制每日模型消耗。`bot.tokens` 和 `bot.cost_micros` 按套餐内用量展示。

参考[机器人配置示例](../deploy/examples/bots.example.json)。正式环境先建立专用任务，把 `owner` 和 `task` 换成真实任务所有者和任务 ID。每个社交房间使用独立任务，任务读权限应只授予允许阅读该房间历史的人。聊天文本、回复会持久化并进入续接包，模型服务可收到该房间的相关历史。启用前应告知参与者并确认数据处理范围。

- 开发环境 `bots.demoEnabled=true` 提供 `assistant`、`companion`、`group`、`expert` 四个 API 绑定，模型返回带演示标记的本地回复。
- 正式环境关闭演示，设置 `bots.existingSecret`。Secret 包含 `config.json` 和示例中各个凭据文件，API 只读挂载到 `/run/bots`。改动后更新 `secretRevision` 触发滚动升级。不要将密钥填入 values、URL 或公开套餐模板。独立运行可用 `CONTINUITY_BOT_CONFIG_FILE` 或 `CONTINUITY_BOT_CONFIG`。正式和演示机器人须匹配价格表环境。
- `models` 的键对应 `bot_models`。可分别配置 OpenAI Chat Completions 兼容、Anthropic Messages 和 Gemini generateContent 格式的完整 HTTPS 地址，使用各厂商提供的实际模型名。`expert` 还需要 `domain`。API 侧网络策略 `networkPolicy.externalEgress` 需允许相应 HTTPS 出站。部署示例中的 `.invalid` 地址不能用于真实调用。
- `platform=api` 支持自建渠道适配器。原生社交回调为 `POST /v1/bots/{botID}/webhook`。设置公开 HTTPS 入口，平台请求必须完整透传原始请求体和验证头。每个绑定固定接收与回复的房间。群聊要求明确提及机器人的独立标记。
- [Telegram](https://core.telegram.org/bots/api#setwebhook) 回调的 `secret_token` 与 `secret_file` 一致，`room` 为聊天 ID 字符串。群聊 `mention` 示例为 `@example_bot`。[Slack](https://docs.slack.dev/apis/events-api/) 配置签名密钥和 Bot Token，固定 `team` 与 `room`，订阅群聊 `app_mention` 或私聊消息，群聊示例为 `<@U_EXAMPLE>`。Telegram 和 LINE 可按配置接收附件，其他渠道处理文字。真实社交平台需要在其管理端配置回调和权限。
- 入队与额度预占同事务。平台更新 ID 或 API 幂等键避免重复入队。模型失败释放预占。对外发送结果不明时记为 `delivery_unknown`，保留额度并停止自动重发，以免重复发送。当前应由运营人员核实结果。
- 未配置机器人或当前范围没有匹配绑定时，相关套餐不会出售。配置中的某个套餐允许多种角色或模型时，实际可调用的组合仍由绑定决定。测试及上线前逐一检查所有预期绑定。

## API 与验证

查看 [OpenAPI](../api/openapi.yaml) 和 [协议说明](protocol-profile-v1.md)。Go、Python、TypeScript、Swift、Kotlin、.NET SDK 都提供查询套餐、下单、提交消息和查询轮次的接口。

| 请求 | 说明 |
| --- | --- |
| `GET /v1/billing/plans?organization_id=…` | `billing:read`。个人省略组织 ID，返回当前目录、有效权益、已用量和过期时间 |
| `POST /v1/billing/plan-orders` | `billing:write`。请求体包含 `billing_account_id`、`plan_id`、`version`、`quantity`，组织订单加 `organization_id`。传入稳定的 `Idempotency-Key` |
| `POST /v1/billing/invoices/{invoiceID}/payments` | 使用已有支付渠道及独立幂等键。支付确认后重新查询套餐 |
| `POST /v1/tasks/{taskID}/bots/{botID}/messages` | 任务所有者传入 `{"text":"你好"}` 和稳定的 `Idempotency-Key`。响应为 202 及轮次 ID |
| `GET /v1/tasks/{taskID}/bot-turns/{turnID}` | 查询轮次状态与回复，已完成的轮次可随续接包读取 |

条数耗尽返回 `429 message_quota_exceeded`，批量同步按事件返回同名错误，保留原签名事件待额度恢复重试。机器人权限不足返回 `403 bot_plan_required`，回复次数用完返回 `429 bot_quota_exceeded`，云空间不足返回 `507 cloud_quota_exceeded`。

开发验证使用 `go test -coverprofile=coverage.out ./...`、`go test -race ./...`、`make test-sdk`、`make helm-lint helm-template`、`make smoke-test`、`make test-device-sdk`。数据库集成测试必须指向专用测试库，不能指向开发集群的业务数据库。真实云、支付和社交平台在独立测试账号中逐项验收。
