# r54 候选报价（离线）

只生成/核对候选新单面值。没有 stage、发布、真实扣费或退款入口，不读数据库。支持六个冻结价源：#4/claude-max 的 Haiku 5.5 (1904)、Sonnet 5.5 (1896)、Fable 5.2 (1895)，#7/gpt-plus 的 Terra 6.1 (1898)、Astra 6.2 (1899)、Sol 6.2 (1900)。它们在本批冻结清单中各有一个无条件档。新增模型、分组、上下文档须独立审查；其他渠道的同名模型也不匹配。

从 server 模块目录运行（PowerShell，已有本地 Go 依赖）：

```powershell
$env:GOPROXY='off'
$env:GOSUMDB='off'
$env:GOTOOLCHAIN='local'
$env:GOFLAGS='-mod=readonly'
'{"model":"claude-haiku-5-5","channel":4,"group":"claude-max","usage":{"input_tokens":16,"output_tokens":4,"cache_read":0,"cache_write_5m":0,"cache_write_1h":0}}' | go run ./cmd/ztapi-xcloud-r54-price quote
'{"model":"claude-haiku-5-5","channel":4,"group":"claude-max","usage":{"input_tokens":16,"output_tokens":4,"cache_read":0,"cache_write_5m":0,"cache_write_1h":0},"actual_cash_micro_u":2,"proposed_quota":2}' | go run ./cmd/ztapi-xcloud-r54-price check
```

输入必须是**已拆分且不重叠的计费用量**。GPT 的普通输入已扣缓存，通用写为 cache_write；Claude 是不含读写缓存在内的普通输入，短写为 cache_write_5m。每个已报价维度必须显式给出非负整数；只有确认为零才能填 0。输出取最终累计，不重复加思考或增量。命令重建旧草稿下限，不声称读到了现网零售价。model 的 BuildZTAPIXcloudR54CandidatePrice 也可传入对应的冻结父价源以保留更高单位价；该函数不写回父记录。报价与实扣用不同字段，check 只核算外部提供的金额，不鉴定回执来源、不产生授权。

1. 按冻结档分别求和：采购单价及原零售单价都是每百万 U，以 token 数相乘即为微 U。分组和采购折现已包含在采购单价内。假设供应商**整单**按微 U 四舍五入，得 D；原站内面值按每 quota = 2 微 U 单笔四舍五入，原正额不到 1 quota 的保底不变。
2. 令 q = max(原站内 quota, ceil(7D/11))。因此对每个已接受用量和该模型成本，11 × (2q) ≥ 14D。它是满足不降原价和原人民币压力线的最小整数解：D = 11k + r，r 从 0 到 10，只需 7k + ceil(7r/11)。这是任意非负整数的恒等式，不依赖 23 笔样本。保留账本的 int32 上限；不能表示的单价维度或整单直接拒绝，不会溢出后放行。
3. **有条件的全域保证，不是供应商成本担保。** 实际成本不高于 D 时上述不等式才涵盖实扣；check 更严格，要求已核对的实际微 U 与预测完全相同，且提议面值与生成值相同，否则阻断，不按照更高实扣临时追价。例如 Haiku 21 普通入/24 出，理论成本 7.05 微 U；整单 half-up 得 7，需 5 quota；若上游向上取整到 8，就需 6 quota，check 拒绝原假设。逐项取整、最低收费、额外上游调用或用量偏差同样不能用样本最大误差兜底。
4. 无其他平台费、默认客户倍率、赠返与已核对的换汇压力口径才适用；供应商取整/用量上界、平台费、精确渠道正式验证、价格公开展示与实际结算/退款一致性等仍需另证。即使 check 成功也输出 blocked_preview_only。旧策略、已冻结请求与生产计费路径不调用此工具；不把候选面值当收入或供应商实扣。
