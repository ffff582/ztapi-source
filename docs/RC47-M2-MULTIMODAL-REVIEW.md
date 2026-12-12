# RC47 M2 服务端多模态验收

范围：`rc46-workbench-server-20261209/server` 及本文档。没有连接生产、读写生产库、调用收费上游、发布或打包；客户端及原生 EXE 未改动。

## 准入与冻结

- 正式联合模式 `allActiveUsers && jointExecution` 只对已批准的模型、同源模型名、供应商家族、固定渠道和映射跟踪数据库当前发布。当前版本和快照 ID 不得低于配置下界；启用渠道、用户组、凭据指纹、出站协议和实时单价仍须通过。专用 RC39 采样和显式账号策略仍精确钉死原快照与价源。
- 新预留将当前 `Version`、`workbench_snapshot_id` 和价源版本写入 `PriceSnapshotJSON`；派发从同一账号、Task Key、task、hold 和协议的未派发预留恢复原价。原始请求 SHA-256、预扣上限、出站校验及结算比较不变。M2 前旧预留仅在去掉新增字段后仍能逐字节复现原价时继续派发，否则拒绝，不换价、不替它派发。
- 工作台允许已签约的多模态聊天模型，仍按 token 计价。不接纳图片生成、视频等独立媒体账本契约。视觉需要模型与渠道匹配、独立的已审回执和每图 Token 下界；已钉住的历史视觉回执不随调价失效。
- Yunxin 三款新增 GPT 的缓存写入兼容仅接受工作台 #2 原生 Responses、精确映射、聚合值及两档 TTL 同时显式为零。非零、缺字段、冲突或其他线路仍按原账务保护处理。

## 路由矩阵

只读源：[香港发布目录快照](E:/ZTAPI/evidence/yunxin-full-sync-v7-20261210/hk-catalog-snapshot.json)，SHA-256 `6C03DFD6885A68994FDE847FC36DB83B9843993B57775665D8BB018C1C76D153`。`published=1` 的 29 个公开模型名与路由测试集合逐项一致。快照是时点证据，不等于上线读回或供应商收费回执。

| 模型 | 已实现的候选路由 | 图片下界 |
| --- | --- | --- |
| Sonnet 5.5 | #4 原生 Messages；#2 Messages → Chat，映射 `claude-sonnet-5-5-hc` | 6,656 |
| Kimi K2.5 | #2 Responses → Chat，`kimi-k2.5` | 8,192 |
| GPT-5.6-Luna / GPT-6-Astra / GPT-6-Sol | #2 原生 Responses，使用快照中的三个 `-hc` 映射 | 12,288 |
| Gemini / Qwen 候选 | 精确型号和渠道对，Responses → Chat；不自动发布 | 12,288（候选预扣下界） |

Kimi K2.6 / K2.7 Code 保持纯文本。Sonnet 两种路由均有代码和离线验证，部署策略一次仍只钉一个渠道，不自动倒换。快照中的 Sonnet 最新候选价源使用 #4 专属 token quota guard；若改用 #2，需另有 #2 当前发布与合规报价，不可借用 #4 的价源。新增路由的真实文本及独立视觉回执由运营终审核对：本轮未写入模拟 hash、未尝试替换真实证据。

## 离线门禁

- [端到端回归](../server/router/ztapi_workbench_m2_media_e2e_test.go)：7 条线路通过。每条都验证目录公布视觉能力、两条用户消息合计 3 图的预留与保序出站、一次派发、一条供应商请求关联、一次结算及钱包与 Key 余额。上游使用进程内模拟传输，账本使用本地 SQLite。
- [同路调价回归](../server/router/ztapi_workbench_m2_publication_test.go)：保留已预热的旧别名缓存，DB 发布升版后目录仍提供看图；错 Key、错协议和采样任务不能借正式网关恢复预留。端到端用例覆盖 Opus `1659/v13 → 1665/v14`，旧 hold 在发布升版后仍用旧快照，下一笔使用新价源。Opus 夹具改变供应商成本而零售价不变，因此另用 Kimi 零售价翻倍夹具实证：旧单预留 137,255 / 实扣 90 配额，新单预留 274,510 / 实扣 180 配额，逐笔释放差额。
- [跨轮边界回归](../server/service/ztapi_workbench_m2_image_test.go)：四种协议检查全请求累计 3 张 / 4 MiB、真实 MIME、解码长度、摘要、顺序和所在用户消息；拒绝增删、替换或跨消息挪动图片。
- 无外部依赖下载，未配置生产数据库或 Redis。以下工作台及关联计费筛选运行退出码 0；这不是全仓 Go 测试或生产 MySQL 验收。另一次无筛选的 `./model` 验证触及包超时，不记为通过。

```powershell
$env:GOPROXY='off'
$env:GOSUMDB='off'
$env:SQL_DSN=''
$env:LOG_SQL_DSN=''
$env:REDIS_CONN_STRING=''
go test -count=1 -timeout 20m -p 3 ./model ./service ./service/openaicompat ./relay ./relay/common ./relay/channel/openai ./router ./middleware -run 'Workbench|Yunxin.*(CacheWrite|TTL)|ResponsesUseChatCompletions|ZTAPIPublicationSnapshot|ModelMapped|PriceReduction.*(Route|Snapshot)'
```

客户端未改动，6/6 原生 EXE SHA-256 与安装器锚点一致，未重跑客户端套件或打包。可送主架构师离线终审；生产策略未切换，未验证供应商新线路的真实可用性，也未把预置路由算成已发布。
