# Xcloud 输入侧扣款采集

本命令支持单轮和常驻轮询。它只写与本站登记派发精确对应的实际扣款；干净轮询另行续同型号、同渠道、同凭据的健康心跳。心跳不是完整账期或零成本证明。它不发模型请求，不迁移表，不改客户账本、路由或报价。

## 供应商证据

以下为已归档的历史验收证据，无须重复发起付费请求。

| 取证项 | 已证实 | 未证实 |
| --- | --- | --- |
| 账单 | `probe-remaining-serial.mjs` 与 `prepare-reviewed-costs.mjs`：固定 HTTPS 主机 `www.xcloudtoken.com`，Bearer 请求头，`GET /api/log/token`，HTTP 200 且 `success=true`，读取 `data[]` 或 `data.items[]`。 | 没有页参数、末页、保留长度或一致性快照的可靠契约。 |
| 请求身份 | `finance-reviewed-r54.json` 索引的 23 个已有收据：供应商响应头 `X-Oneapi-Request-Id` 对应唯一消费行的 `request_id`。按模型、分组严格匹配。 | 不把客户端 ID、响应体 ID、供应商再下一跳的 `upstream_request_id` 或时间相近当成本站请求。 |
| 账单身份 | r44、r46、r54 的重复对照中，37 次重访有 19 次列表行号变化。沿用已有审核按同 Key、唯一消费行的请求 ID 识别样本；生成域隔离的散列作为本地幂等键。 | 散列不是供应商独立流水号。同请求多笔、同一行修订或新旧记录不可区分时不做自动追加。 |
| 实扣 | `type=2`、正整数 `quota`、`created_at`、`model_name`、`group`、`request_id`。以 `GET /api/status` 确认每 credit 为 500000 quota；在经复核的 0.5 U/credit 充值批次内，每 quota 恰为 1 micro-U。 | 这不是所有账户永久享有的现金汇率。余额差、token 数、报价和 token 估算均不能代替行实扣。 |
| 钱包 | `probe-remaining-serial.mjs:111`：同 Key 的 `GET /api/usage/token/` 有 `total_used`、`total_available`、`expires_at` 和模型限制；旧验收在隔离请求前后对差。 | 未证明 `total_used` 是从不冲回的总借方发生额，或账单和钱包具有共同的已完成序列。 |

## 运行

从 `server` 模块构建：`go build ./cmd/ztapi-xcloud-margin-watch`。数据库必须已由主服务迁移。无参数仅返回用法，不连接供应商。

- `collect-visible`：对一个 Key 执行一轮。只用固定 HTTPS 主机和经核验的 GET 路径，不跟随重定向、不把 Key 放进 URL。限每次读取 15 秒、2 MB，最多 2048 条可见行；超过上限整轮失败，不截取后报健康。大账单按凭据和请求编号分批检查，没有本站请求的批次不逐行查询。
- `collect-visible --watch`：每轮 90 秒上下文，轮次之间等待 60 秒，直到 SIGTERM 或中断；网络或认证错误不续心跳。本模式不需要专属 Key、钱包基线、全历史分页或新模型验收。
- `capture-prelaunch NEW_FILE`、`check-delta BASELINE_FILE`：**可选、无数据库连接**的隔离诊断。仅对限额且精确限制本组三个型号的 Key 读取钱包、可见账单、再读钱包；两次计数和有效期必须相同。新建文件不覆盖，HMAC 绑定凭据，只存散列和计数。比对旧行不丢不变，两边余额差与新增正扣款总和一致。诊断不写实扣，不发心跳，不作为上架前置。
- 单轮退出码：0＝该 Key 对应的三个型号均已提交健康观察；1＝失败或有型号未续；2＝参数错误；3＝隔离诊断完成。常驻模式输出每轮计数和未续型号，不输出原始请求 ID、账单内容、密钥、连接串。健康观察成功不等于派发放行，暂停/待核查条件由 model 独立判断。

### 运维注入

| 环境变量 | 前提 |
| --- | --- |
| `XCLOUD_MARGIN_TOKEN` | 针对实际派发使用的原 Key，不接受替代账户的读取结果。秘密由受信运维注入，不在命令行传入。 |
| `XCLOUD_MARGIN_BASIS_FILE` | 受保护的审核清单。JSON 字段：`group`、`credential_sha256`、`quota_per_credit`（500000）、`cash_u_per_credit`（字符串 `"0.5"`）、`valid_from_unix`、`valid_until_unix`（左闭右开）、`rate_evidence_sha256`。 |
| `XCLOUD_MARGIN_RATE_EVIDENCE_FILE` | 财务已核实的账户、批次、期间和折扣依据；须与清单散列相等。程序验证内容未变，不替代人工核实凭据和充值事实。 |
| `XCLOUD_MARGIN_DB_DRIVER`、`XCLOUD_MARGIN_DB_DSN` | 仅常规轮询需要；mysql 或 postgres，DSN 设置连接超时。只给读结算与监测登记、写监测表所需权限，不给业务账本写权限或 DDL。 |
| `XCLOUD_MARGIN_STATE_DIR` | 仅常规轮询需要；预先建立且仅限服务账户写入的持久本地目录。每 Key 一个非阻塞进程锁；同一 Key 的轮询必须使用同一持久卷，不得在多个互不共享状态的主机重复运行。Windows 用目录 ACL 保护。 |

### 请求与隔离

三款 Claude 只认 `claude-max` / 渠道 4，三款 GPT 只认 `gpt-plus` / 渠道 7。每轮先取完并索引所有可见行，再按 `XcloudSampleMatch` 查监测登记；监测表保存的供应商网关 ID、真实凭据指纹和型号才构成匹配。**不用**通用计费尝试的协议 ID。历史和其他账户未登记的行不导入，也不当作任何本站派发的零扣款凭证。

已匹配的唯一正扣款由 `RecordXcloudSampleDebit` 再核身份并幂等入库。相同请求出现多行、已登记 ID 被改标型号或组别、金额/证据修订、无法唯一归属或记录失败，均不按成功处理。已定位的异常在状态目录留下凭据及型号专属的隔离标记；即使下一轮该行滚出列表或进程重启，该型号仍不续心跳。应核原始账单、本站登记及存储状态后再由授权运维处置标记，不能用清理目录绕过隔离。对无法定位型号的登记查询错误，整轮不续心跳。

干净路由调用 `ObserveXcloudSamplePoll`，不调用 `AdvanceXcloudSampleRoute`。空可见列表可以证明凭据可用，但不能结清任何待核请求。此命令不会回写已发出的旧心跳；进程退出、轮询失败或持续缺单，依赖 model 的 32 笔 / 10 分钟待核及新鲜度闸。未知派发仍为 pending，不能由钱包差额或估算补成本。
