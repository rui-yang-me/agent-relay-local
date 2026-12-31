# 自适应调度候选版验收说明

本地开发基线为 551eb79 加派工前工作树中的预检缓存、调度观测和验收记录。保留单模块、根命令及 cmd/relay-go-check。参考 [Go 模块布局](https://go.dev/doc/modules/layout)、[OSV-Scanner](https://github.com/google/osv-scanner) 和 [Zap](https://github.com/uber-go/zap) 的内部实现隔离。

| 范围 | 入口与边界 |
|---|---|
| R01、R03、R07 | internal/assessment/cause.go、adaptive.go。任务、尝试和验收结果分开。保留规模区间、文件数、工具与核验版本。缺少复杂度、截断标志、工具版本时标 unknown。CLI status 和列表显示 assessment、attribution。|
| R02 | internal/catalog、catalog_adapter.go。只消费当前进程的预检结果。环境摘要区分账号环境，缓存命中不累计缺席。3 次完整缺席且至少 10 分钟才确认退役。调用成功回填验证，实时权限与额度仍以 provider 为准。|
| R04、R05、R08 | verification.go、delivery_stats.go。stats -here 在原有次数之外增加按逻辑任务统计的 assessment。耗时按 Go duration 纳秒输出。Token 覆盖与实际费用分开，无法推算的费用不展示。原有 succeeded 保持兼容，不能代替最终验收。只有基线通过、单项隔离测试有明确结论才进入自动质量窗口。组合任务整组失败保留在交付统计，独立归因函数要求独立复现证据。不会额外调用模型拆单。|
| R06、R11 | internal/breaker、outage.go 和 scheduler.go 共用 Gate。传输、实际模型及额度池分别保护，按 30 秒内 3 次同因、默认冷却 60 秒，限流遵从返回的等待长度，最长 30 分钟。availability-v1.json 在开关转换时保存。|
| R09、R10 | internal/assessment/quality.go、quality_store.go。只消费同一工程和模型的可比样本。30 天内基线排除最近 24 小时，基线和短期各至少 10 项，最近 10 个有效任务失败率至少 40%，较基线上升至少 10 个百分点，单侧 Fisher 精确检验 p≤0.05。阈值尚未经过生产校准。|

质量熔断默认执行。用 relay policy status 查看 quality_mode。启动新 worker 前可显式设置 RELAY_QUALITY_MODE=shadow 切回观察。已有 worker 沿用启动时的设置。自动替补须仍在同一额度池和 Carbon 边界内。显式指定保持模型并显示提示。没有合格替补时回到队列。半开只允许同范围一项，未确认租约 30 分钟过期，三项可信通过后恢复，失败退避上限 6 小时。quality-v1-*.json 按摘要分成 32 片，每片最多 8 组，每组 128 条，无提示、原始路径或结果正文。超过窗口的统计不能当成全历史。首次启用不回填旧数据。

## 本地复核

在临时目录设置 RELAY_HOME 后运行下列命令，二进制输出到工作树外。

```sh
go build -o "$RELAY_HOME/relay" .
go build -o "$RELAY_HOME/check" ./cmd/relay-go-check
go vet ./...
go test ./...
go test -race ./...
go test -run 'TestCandidateQualityExecution|TestAutomaticExcludesCoolingModel|TestShadowWindowAndIsolation|TestPoolRestore' .
```

执行模式以合成时钟、临时状态文件、真实候选选择与回退函数验证。实际 ACP 派工来自已安装版本。没有用生产任务试验降权、跨工程自动学习或生产故障注入。

## 本轮证据与边界

| 任务 | ACP 模型 | 从提交到完成 | 结果 |
|---|---|---:|---|
| 目录 | Helium High | 120 秒 | 迁入 catalog，接入环境隔离缓存 |
| 任务归因 | Neon High | 378 秒 | 对齐现有故障代码 |
| 验收与统计 | Neon High | 342 秒 | 修正跟踪器变量名并补根包统计测试 |
| 质量窗口 | Carbon Medium | 557 秒 | 拆分同名类型，修复单工程异常解释 |
| 冷却与探针 | Carbon Medium | 797 秒 | 修复新限流通知在半开时未更新冷却的问题 |

五次均使用 ACP，无 CLI 降级。候选版读取五条旧历史时显示五次生成、零次有证据的验收通过，正确保留未知通过率。模型输出包含需要整合修复的代码，不能把这五次生成当成独立的质量基线。

本地合成 64 个范围，每范围 128 条样本。各方案测 30 次读取，整文件 P95 12.92 ms，分片后 2.22 ms。平均每次分配由 10,466,685 字节降为 540,386 字节。该实验只包含状态读取与 JSON 解码，未测整个派发链路、生产长期常驻内存或真实模型质量收益。

TestCandidateExecutionThroughQueue 替换临时 PATH 中的 agy，通过真实队列执行入口验证 Helium 冷却后选 Neon。TestCandidateQualityExecution 验证影子模式、显式选择、同范围单探针、分阶段恢复。TestQualityNoEvidenceReleases 验证无结论释放及未知存储版本降级。旧任务不反推缺失验收证据。对联合验证，自动流程只看确定的单项证据，缺少独立复现的组合结果不参与自动降权。
