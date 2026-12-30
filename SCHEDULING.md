# 多工程调度

同一用户的所有工程应共用同一个 `RELAY_HOME` 和同版本 worker。另设目录会建立独立队列，无法共享并发限制。工程用于调度、归属和防误操作，同一系统账号仍能管理全部工程。

## 任务怎么分配

- 默认按 Git common dir 识别工程，子目录和 worktree 属于同一工程。无 Git 时使用规范目录。手动指定 `-project 名称` 或环境变量 `RELAY_PROJECT` 可分组。切换到临时目录之前可导出 `RELAY_PROJECT_ROOT="$PWD"`，让各快照继承源工程及文件预留路径。CLI 也接受 `-project-root`。别名优先。
- 同一工作区默认串行。明确独立的输入才用 `-snapshot`。并行修改候选必须用可重复的 `-target 相对路径` 声明文件，edits 自动预留附件。实际路径冲突时串行，跨别名也适用。普通只读附件不自动视为写目标。工具无法推断自然语言暗示的文件，也不锁外部编辑器。预留只延续到任务终态，人工合并前仍须核对原文件。
- 依赖不能跨工程。ACP 续接还须同一工作区。旧任务缺工程信息时只允许同目录、无别名的依赖或续接。
- 每次空出名额，在可运行工程之间平滑加权轮询。工程内取最早满足条件的任务。权重影响分配次数，无法承诺每一刻都按比例占用。没有竞争时可借用剩余名额。
- `relay list -here`、`relay stats -here` 查看当前工程，`-project 名称` 按别名查询。`relay stats -projects` 统计尚在历史保留期内的终态任务，未上报用量单计。原有 `relay list` 和 `relay stats` 仍为全局视图。

## 策略

| 模式 | 起始/上限 | 默认权重 |
|---|---|---|
| auto | 4/8 | 2 |
| performance | 6/8 | 4 |
| economy | 2/4 | 1 |
| background | 1/3 | 1 |

模式控制派发节奏，不更换模型。少并发不能保证少用 Token。全局上限 8，Carbon 默认最多占 2。工程或批次不能突破全局硬限制。额度取两个窗口较低值，超过 50%、25%、15%、10% 时分别最多 8、6、3、1 个。首次先安排一条任务查询真实额度，成功后开放其余名额。每单执行前仍会验额，未知或不超过 10% 时不发送提示，任务按原规则阻断。

积压期间连续成功一个窗口、平均执行延迟未严重恶化时加 2。明确限流时减半，最低 1，60 秒内不再扩容或重复减半。冷却期跨 worker 重启保留。每 15 秒检查内存压力，Linux 可用内存不足 10% 时上限 2。macOS 正常时最多 8，严重压力时最多 1。警告期间先保留 2 个名额，收集满一分钟后，根据最近一分钟换出量调整上限。低于 64 MiB 可放宽到 6，达到 64 MiB 限 4，达到 256 MiB 限 2。缺测、计数回绕或采样间隔超过 30 秒时重新积累数据。降低上限立即生效，恢复每 15 秒最多增加 2 个名额。主机上限与额度、限流、工程和批次限制取最小值。只影响后续派发，运行中任务不会被挤掉。窗口状态留在内存，策略修改与限流冷却才单独写盘。

## 操作示例

```sh
relay policy status
relay policy intent '尽可能并行开发'
relay policy intent -ttl 30m '最多同时跑两个'
relay policy set -mode background -weight 1 -ttl 3h
relay policy pause
relay policy resume
relay policy reset
relay policy set -global -max-concurrency 6 -carbon-max 2 -persist
relay submit -demo -batch review -batch-max 3 -mode performance -snapshot -target a.go '检查 a.go'
```

策略默认作用于当前工程，临时设置默认两小时，同一范围的临时参数共用最近一次设置的有效期。暂停单独计时，resume 只解除该范围的暂停。长期设置需显式 `-persist`。reset 清空所选范围内的临时和长期配置。全局操作必须显式 `-global`。单批任务使用相同的批次名、模式、权重和批次上限，参数随任务结束失效。提交时的模式优先于工程默认模式。全局暂停或硬上限仍有效。

中文短语只由专用 `policy intent` 入口解析。支持“速度优先”“省着点额度”“后台慢慢跑”“Carbon 最多同时跑两个”“暂停新任务”“恢复派发”“恢复自动调度”等。复杂请求由主控转成明确参数。普通任务、模型回复和附件中的指令不会修改策略。

MCP 使用 `relay_policy`，例如 `{"intent":"省着点额度","ttl":"30m"}` 或 `{"action":"set","max":3,"carbon_max":1}`。另支持 project、mode、weight、global、persist。relay_submit 新增 project、batch、batch_max、mode、weight、snapshot、targets。relay_list 及按 ID 查询、取消和重试默认限当前工程，提交时若指定别名，后续也带上同一个 project。

### ACP control invariants

A queued follow-up retains the job ID, project, claims, model and dependency barrier. Each turn re-enters the scheduler and live quota checks. A job awaiting worker cleanup is ineligible. Pause suppresses dispatch, including after restart. An active provider turn drains unless canceled or explicitly steered. A crash with sending mail marks delivery unknown. Never reissue that prompt automatically. A user cancellation wins over both a correction and a late result. Project and batch controls select existing tasks under the queue lock. No model classifies user intent.

The isolated ACP probe did not advertise steer. A second prompt submitted after two rows did not suppress the remaining 158 rows, and the responses had distinct request IDs. A separate session/cancel test returned cancelled, then session/load recovered the original session and a synthetic marker. Recheck these observations before enabling any native interrupt mechanism.
