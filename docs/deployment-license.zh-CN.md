# 官方服务的部署授权

源码继续按 [Apache License 2.0](../LICENSE) 发布。以下差异描述本仓库默认构建的运行行为。修改源码、替换验签逻辑、复制整套数据库或退回旧版本可能绕过限制。部署授权无法禁止第三方在 Apache-2.0 允许的范围内商用或分发分支。

## 开源体验版与授权版

| 部署状态 | 单个任务能新增的同步消息 | 已有数据和套餐 |
| --- | --- | --- |
| 开源体验版 `trial` | 初始化后 14 天可接续多条，受原有套餐约束 | 免注册授权，无需联网，默认免费套餐每天 10 条 |
| 开源体验版 `community` | 体验期结束后，每个任务一条，按任务全历史计数 | 保留历史、制品、下载、导出和幂等重试 |
| 授权版 `licensed` | 支持多条，仍受原有套餐约束 | 价格、免费额度、加油包、存储、带宽、机器人权益、账单和支付流程与体验期相同 |
| `expired`、`revoked` 或 `invalid` | 同 `community`，已经同步过消息的任务暂停新增对话 | 有效授权恢复后，使用原事件 ID 重试待发消息 |

部署授权和租户套餐分别判定。购买套餐不会激活部署，授权也不会增加套餐额度。运营者应先确认授权正常再对外售卖套餐。该机制不自动关闭支付。面向已有付费租户上线前，请预先完成激活并监视到期时间。

计数与 `internal/metering` 中的 `sync.message` 使用同一份类型表。任务内所有设备、成员和分支共享第一条。对话之外的知识、进度、制品和回执保持原有计量方式。它们不提供额外的同步消息额度。去重、部署授权、套餐扣减和持久化在同一任务锁或数据库事务中按序执行。拒绝时 REST 返回 `403 deployment_license_required`，批量同步逐条返回同名错误。拒绝不会扣费。不删除或改写已接收的事件。

## 激活、自动续期与恢复

1. PostgreSQL 首次运行迁移 `019_deployment_license` 时生成随机部署 ID 和体验起点。已有数据库升级时也从这次迁移起算。多副本共享同一条记录，普通重启或升级不会延长体验期。内存模式的 ID 和数据都只存在于进程生命周期内，适用于临时演示。
2. 运维人员使用已有 `X-Bootstrap-Token` 调用 `GET /v1/license`。仅把响应中的 `deployment_id` 交给发行方。切勿提交管理令牌、租户数据或聊天记录。发行方在独立系统审核、签发并安全交付本部署专属的 `config.json`。文件包含 `url`、`activation`，私有 CA 场景还包含 `ca_pem`。仅支持 HTTPS。
3. 将文件放入 Kubernetes Secret。以下示例只操作本地开发集群。生产部署应通过独立安全渠道注入 Secret，使用实际授权网关域名及对应网络策略。签发服务和私钥无需部署在客户环境中。

```sh
kubectl --context rancher-desktop -n agent-continuity-dev create secret generic acp-activation \
  --from-file=config.json=/secure/config.json
helm upgrade agent-continuity deploy/helm/agent-continuity \
  --kube-context rancher-desktop -n agent-continuity-dev --reuse-values \
  --set-string license.existingSecret=acp-activation -f /secure/issuer-network.yaml --wait
```

`issuer-network.yaml` 只描述网络访问目标。`license.peers` 接受 Kubernetes NetworkPolicyPeer 数组，`license.port` 为目标端口。生产可限定网关 IP 段和端口。非 Kubernetes 部署通过 `CONTINUITY_LICENSE_CONFIG_FILE` 指向同一文件。未设置该文件时没有授权网络请求。

4. 服务启动时刷新，此后每小时刷新，失败后间隔一分钟重试。请求仅携带随机部署 ID 和激活凭据。主服务使用构建时固定的 Ed25519 公钥验签，核对部署、功能、版本序号和时间边界。验证成功才持久化新的签名租约。每份租约最长 24 小时，不能超过合同终止时间。签发服务临时离线时仍可使用尚未过期的已验证租约。正常联网时撤销在下一次刷新生效，离线时可能延迟至租约到期。请为服务和数据库配置可靠时钟。
5. 续期由发行方更新授权，客户沿用原激活文件。需要立即生效时，运维人员可调用 `POST /v1/license/refresh`。没有挂载激活信息返回 409，刷新失败返回 502，保留上次已验签租约。`GET /v1/license` 可查询 `edition`、`multi_message`、`trial_until`、`expires_at`、`lease_until` 与 `revision`，不返回凭据。`trial_until` 为 UTC 时间，另两个到期字段为 Unix 秒。已显式撤销或过期的授权不会回退到未用完的体验期。

## 验收

`go test -race ./internal/license ./internal/storage/memory ./internal/httpapi` 覆盖签名篡改、绑定错配、修订回退、TLS、权限、边界时刻、首条限制、幂等和历史读取。私有服务另有独立端到端测试。请勿修改真实租户库的时间或授权记录来模拟到期。
