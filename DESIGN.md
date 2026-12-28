# Agent Relay Local v0.1 设计方案

## 1. 背景与设计目标

Agent Relay Local（仓库 `agent-relay-local`）是面向 macOS / Linux 的本机异步任务中继工具，基于 Go 1.27.1+ 标准库构建，无第三方依赖与数据库，编译为单一可执行文件，采用 MIT 许可证开源。

项目面向个人开发者「主控 AI 拆解、审查与验收，后台工具异步执行」的协作模式。早期过度复杂的常驻编排初稿已弃用，v0.1 坚持三项约束：

- **调度层零智能**：排队、锁、依赖与选模均按确定性本地规则执行，调度层不调用大模型做管理。
- **候选文本不落仓**：下游仅返回文本候选，不写回代码仓库，不自动验收。
- **按需拉起与显式恢复**：空闲零进程占用，异常不自动重放，状态变更可追溯。

## 2. 包结构与代码契约

所有 Go 源码位于仓库根 `package main`，各导出结构体的 JSON 均采用同名全小写显式 tag（如 `workspace`、`depends`），字段顺序与文件职责严格如下：

- `types.go`：
  - `Request{Prompt, Workspace, Kind, Model string; Demo bool; Depends []string}`：`Kind` 默认 auto，入队前解析为 light、standard、design 或 complex；`Workspace` 为本机工作区绝对路径，仅作同工作区串行锁键，不提供给模型。
  - `Job{ID string; Request Request; State, Model, Message, Output string; Created, Updated time.Time; Cancel bool}`：`State` 取值 `queued`、`running`、`succeeded`、`failed`、`blocked`、`interrupted`、`canceled`。
  - `Choice{Model string; Remaining float64; Reset string}`：`Remaining` 取值范围 `0..1`；`Reset` 仅在选模预览且上游提供时返回，`Job` 无此字段。
- `queue.go`：定义 `Submit(r Request) (Job, error)`、`Get(id string) (Job, error)`、`List() ([]Job, error)`、`Cancel(id string) (Job, error)`、`Retry(id string) (Job, error)` 与 `Worker() error`。存储目录为 `RELAY_HOME`，默认 `~/.agent-relay-local`。
- `main.go`：定义 `main()` 与 CLI 路由；私有子命令 `_worker` 调用 `Worker()`。
- `mcp.go`：定义 `MCP(in io.Reader, out io.Writer) error`，提供 MCP stdio JSON-RPC 服务。
- `provider.go`：定义 `Select(ctx context.Context, r Request) (Choice, error)` 与 `Execute(ctx context.Context, r Request, c Choice) (string, error)`，两者同时处理 `Demo`。
- `acp.go`：定义 `ProbeACP(ctx context.Context) (string, error)`，仅执行协议协商。

## 3. 交互入口、调度与存储

### 3.1 CLI 与 MCP 双入口

主控 AI 可通过 CLI 或 MCP stdio 接入，两者均直接调用 `queue.go` 的同一套队列方法：

- **CLI 公开命令**：包含 `help`、`submit`、`plan`、`status`、`list`、`result`、`cancel`、`retry`、`accept`、`stats`、`policy`、`compare`、`gc`、`mcp`、`acp-probe`（另设私有命令 `_worker`）。
  - `submit` / `plan` 参数仅含 `-demo`、`-file`、`-workspace`、`-kind auto|light|standard|design|complex`、`-model`、`-after`。
  - CLI 支持按需 `-file` 文件快照（提交时读取内容并拼入提示材料）；`plan` 仅调用 `Select` 预览选模与配额结果，不入队不执行。
  - `accept <id>` 显式验收成功任务，清理原输入并保留结果；`stats` 输出本地按模型聚合统计（含可用 Token）与目录字节占用（Antigravity 原生会话仅统计大小，绝不自动删除）；`gc` 手动强制执行清理。
- **MCP stdio 工具**：新增 `relay_policy`，保留 `relay_submit`、`relay_status`、`relay_list`、`relay_result`、`relay_cancel`、`relay_retry`（不新增验收/统计/清理工具，不变更对外版本号）。`relay_submit` 仅接受结构化参数（文本 `prompt`、`kind`、`model`，布尔 `demo`，字符串数组 `depends`），不读取本地文件；其余单任务工具均通过 `id` 操作。

### 3.2 按需 Worker 与本地队列

```text
CLI / MCP ──▶ queue.go (Submit / Get / List / Cancel / Retry)
                  │ 跨进程 flock + 私有目录 JSON 原子写入
                  ▼
            RELAY_HOME (默认 ~/.agent-relay-local)
                  │ 按需 setsid 拉起独立 _worker
                  ▼
          Worker() (默认 4，最多 8，同 workspace 默认串行) ──▶ provider.go (Select / Execute)
```

- **存储、目录布局与迁移**：队列访问以跨进程 `flock` 互斥，状态写入采用临时文件原子 `rename` 落盘。`RELAY_HOME`（默认 `~/.agent-relay-local`）首次升级时从旧 `queue.json` 迁移为分目录结构：`active.json`（仅活跃任务）、`history/`（按任务 ID 存摘要）、`artifacts/`（分离保存终态输入与输出正文）、`stats.json`（长期按模型聚合统计，含可用 Token）、`logs/`（轮转并脱敏的日志）与 `tmp`（私有临时目录）。**升级提醒**：仅在所有旧实例停止后升级，不要混用新旧版本访问同一 `RELAY_HOME`。
- **保留期、容量预算与按需清理**：成功任务可通过 `relay accept <id>` 显式验收（清输入、保留结果）；未验收或失败任务正文保留 7 天、摘要保留 90 天；`logs/` 最多 20MiB；历史总预算 200MiB，容量压力下可提前清理，但始终保护活跃任务及所需依赖，无全机硬限制。清理按需节流触发，**不承诺后台按点自动清理**，可手动执行 `relay gc` 强制回收；Antigravity 原生会话绝不自动删除（`relay stats` 仅统计大小）。结果过期后读取结果报错；`retry` 需要原输入，若原输入已清理则无法重试。
- **按需后台执行**：`Submit` 立即返回 `id` 与 `state`，若尚无活跃 worker 则通过 `setsid` 启动脱离终端的独立 `_worker` 进程；无可执行任务后自动退出。
- **并发与依赖**：[动态并发与工程加权轮询](SCHEDULING.md)，同一 `workspace` 默认串行。`depends` 指定的全部前置任务 `succeeded` 时才运行；任一前置失败、取消、中断或阻断时，后续任务直接标记为 `blocked`。

## 4. 自动选模、配额保护与下游执行

- **自动选模与配额**　CLI 与 MCP 默认 auto，按任务描述的中英文关键词分级。复杂实现（complex）优先 Carbon Medium，架构方案（design）优先 Carbon High。明确的“架构设计”“系统设计”等短语优先于并发、时序等关键词。常规任务（standard）优先 Neon High，摘要与归纳（light）优先 Neon Medium。可显式指定 kind 或 Gemini 模型。五小时和周额度取较小值，不超过 25% 时自动优先同系列 Medium，首选缺失时尝试同系列另一档。额度未知或不超过 10% 时阻断，显式指定的模型不可用时不替换。
- **配额保留**：取 5 小时余量与周余量的较小值填入 `Choice.Remaining`；`Choice.Reset` 仅在选模预览可用时返回，`Job` 无此字段。若任一维度 `<= 10%` 或余量未知，任务立即置为 `blocked`，不承诺在 `blocked` 记录中保存 `Reset`。同配额池内切换模型不补充额度，降级不绕过 10% 保留线。
- **下游执行与 Demo**：支持 cli、acp、auto，CLI 下游真实路径调用本机独立安装的 `agy --sandbox --disable-slash-commands --print-timeout 0`（单任务不限时），在独立临时目录运行并解析 JSON 输出，候选文本仅写入 `Job.Output`，不落仓，按 format 做结构校验后仍需主控验收；权限保护与 `--sandbox` 不等同于强隔离。`Demo=true` 时 `Select` 与 `Execute` 走本地模拟路径，无需登录外部工具即可联调队列。

## 5. 恢复机制与异常恢复矩阵

系统无常驻监控进程，而是通过 worker 存活管道与独立短命监护进程负责回收下游进程组，在正常取消或 worker 崩溃后清理下游进程。当 worker 异常丢失后，**下次任意队列访问**检测到锁已释放，立即触发恢复：将遗留 `running` 任务转为 `interrupted`，若仍有可运行 `queued` 任务则按需重启 `_worker`。

所有非成功终态（`failed`、`interrupted`、`canceled`、`blocked`）均**禁止自动重放与重复消费**，强制中断亦不保证远端不计费，须显式调用 `retry` 生成**新任务 ID**（保留原记录供排查）。`retry` 需要原输入并复用原任务参数及原依赖（`depends`），若原输入已清理则无法重试；若因前置依赖失败导致下游 `blocked`，对失败依赖执行 `retry` 生成新 ID 后，须重新提交下游任务并用 `-after`（或 MCP `depends`）指向新 ID。

| 异常场景 | 处置方式 | 剩余风险与边界（诚实声明） |
| :--- | :--- | :--- |
| Worker 崩溃或被 `SIGKILL` | 由 worker 存活管道与独立短命监护进程回收下游进程组；下次访问检测失锁后，遗留 `running` 转 `interrupted`，按需重启处理剩余 `queued` | 正常取消与 worker 崩溃均会清理下游进程组，但强制中断不自动重放且不保证远端不计费；若多进程同时断电，则依靠后续清理仅处理可确认归属且未上锁的临时文件 |
| 下游完成但结果落盘前崩溃 | 恢复时标记 `interrupted`，不自动重跑 | **重复消费风险**：人工或主控执行 `retry` 会触发二次远端推理，造成重复额度消耗 |
| `cancel` 与完成竞态 | 置 `Cancel=true` 并尝试终止下游进程组；先落盘终态胜出 | 若取消晚于远端请求发出，仍可能消耗该次调用配额 |
| 落盘中途中断或同时断电 | 写临时文件后原子 `rename`，保留旧快照完整 | 可能残留临时文件，不影响有效状态读取；后续清理仅处理可确认归属且未上锁的临时文件 |
| 依赖失败或余量未知/`<=10%` | 任务置 `blocked`，拒绝进入执行 | 配额恢复后可显式 `retry` 创建新任务（需保留原输入）；若为依赖失败，因 `retry` 复用原依赖，重试失败依赖得到新 ID 后须重新提交下游并用 `-after` 指向新 ID |
| 本地存储与数据外发 | `RELAY_HOME` 私有权限与私有 `tmp`，`logs/` 轮转脱敏，按需节流清理与 `relay gc` 回收过期内容 | **明文与非强隔离风险**：权限保护与 `--sandbox` 均不等同于强隔离；提示、`-file` 快照与输出在保留期内仍明文存于本机（正文 7 天 / 摘要 90 天、200MiB 历史预算、20MiB 日志上限，不承诺后台按点自动清理，绝不自动删 Antigravity 原生会话）；真实调用会外发内容，严禁传入密钥或敏感数据 |

## 6. ACP 执行与恢复边界

`acp-probe` 仅协商能力。执行路径复用原有 guardian、私有目录、队列锁与权限边界。按 [ACP 会话建立](https://agentclientprotocol.com/protocol/v1/session-setup) 和 [回合协议](https://agentclientprotocol.com/protocol/v1/prompt-turn) 通过 stdio 发送 JSON-RPC。每次连接先 initialize，再 session/new 或 session/load，必要时 session/set_model 切到精确模型，随后一次 session/prompt。仅处理本会话 session/update 的正文，在 end_turn 后验收。取消时尽力发送 session/cancel，再关闭管道，由监护进程回收进程组。

新任务默认 `auto`，无通道字段的历史任务沿用 `cli`，`acp` 强制使用协议。仅 `auto` 可在确认不兼容且没有发送提示时切换 CLI。发送之前即关闭降级窗口，部分写入、回执丢失、异常结束或拒权都不能再次提交。断流时丢弃未完成正文，任务进入 interrupted，显式 retry 创建新任务与新会话。续接任务必须显式使用 continue。执行前持久化会话 ID，外部接口只使用 Relay 任务 ID。新进程调用 session/load，历史事件在新提示发送前丢弃。禁止同轮并发续接和外部工具授权。续接任务不能用 retry 重放。

## 7. 同类工具对比与资源边界

| 维度 | Pueue | Dagu | Agent Relay Local v0.1 |
| :--- | :--- | :--- | :--- |
| 运行形态 | 常驻守护进程 `pueued` | 调度服务与 Web UI | 单一二进制，按需 `setsid` 拉起，空闲零常驻 |
| 编排重点 | 通用 Shell 队列与分组 | YAML 静态 DAG 流水线 | 轻量 `-after` 依赖与同 `workspace` 串行锁 |
| AI 适配 | 无原生模型与配额感知 | 通用任务编排，已支持 MCP 与 ACP | 原生 MCP stdio、分级选模与 10% 配额保留（ACP 与 CLI 共用独立安装的 `agy`） |
| 取舍 | 适合通用命令托管 | 适合周期化固定工作流 | 放弃常驻服务与 UI，专注主控 AI 异步文本中继 |

**资源与性能边界**：面向单机小队列场景，无活跃任务时不常驻进程；活跃状态收敛于 `active.json`（与 `history/`、`artifacts/` 分离），后台运行期间仅对活跃队列做 JSON 读写与 100ms 轮询，同时受最多并发 8 路独立 `agy` 子进程及独立短命监护进程开销影响。磁盘占用受按需节流清理与 `relay gc` 约束（成功可 `accept` 清输入，未验收/失败正文 7 天、摘要 90 天，`logs/` 最多 20MiB，历史预算 200MiB 且容量压力下可提前清理，保护活跃任务及所需依赖，无全机硬限制）；不承诺后台按点自动清理，绝不自动删除 Antigravity 原生会话。二进制体积、内存与 CPU 实际消耗应以实测为准。

## 8. 实用示例

```bash
# 1. Demo 模式验证本地队列（无需登录外部工具）
./relay submit -demo "梳理 queue.go 的锁粒度"
id="替换为submit返回的ID"
./relay list && ./relay status "$id" && ./relay result "$id"

# 2. 选模预览与工作区串行依赖编排
./relay plan -kind complex "评估状态机边界"
./relay submit -workspace /abs/path/to/repo -file DESIGN.md "提炼风险点"
id1="替换为前置任务ID"
./relay submit -kind complex -workspace /abs/path/to/repo -after "$id1" "补充测试建议"

# 3. 验收成功任务、查看本地统计与手动清理
./relay accept "$id"
./relay stats
./relay gc
```

MCP 客户端通过 `relay mcp` 接入后，调用 `relay_submit` 提交任务（传入文本 `prompt`/`kind`/`model`、布尔 `demo`、字符串数组 `depends`，不读取本地文件），再通过 `relay_status` 与 `relay_result` 查询验收。

## 9. 验证计划与后续演进

### 9.1 验证计划与用户规模采集

- **自动化单测**：覆盖状态机流转、依赖阻断、同 `workspace` 串行、跨进程 `flock`、原子写盘、模拟 worker 崩溃恢复（`running` 转 `interrupted`）、5 小时/周余量 `<=10%` 与未知额度阻断、Demo 回归及 MCP JSON-RPC 协议测试。
- **真实链路手测**：在已登录 `agy` 环境验证 `acp-probe` 握手、真实 `-file` 执行的临时目录隔离及不落仓行为。
- **用户规模采集（无默认遥测）**：程序完全离线本地运行，**不包含任何默认遥测或自动上报**。后续仅通过开源仓库 Issue / Discussion 模板与自愿反馈问卷采集用户规模、并发需求与故障案例；诊断信息须由用户主动脱敏后提交。

### 9.2 按证据推进的后续路线

以下能力在 v0.1 **均未实现**，仅在收集到明确用户痛点与使用证据后分阶段推进：

- **人工审批**：在特定高成本或敏感任务执行前增加确认环节。
- **自动限流**：结合 `Choice.Reset` 自动延后调度受配额阻断的任务。
- **多工具接入**：评估其他 ACP 服务端的会话加载兼容性。
- **配额历史趋势**：在 `stats.json` 本地按模型聚合统计之外，进一步记录配额变化趋势，辅助主控 AI 拆解决策。


## 查询恢复和交付边界

查询重试只包裹 `models` 和 `usage`，单次查询有独立超时，父任务取消会结束退避。执行推理仍然只调用一次。监护进程只从有限长度的标准错误中匹配固定类别，不向队列透传原始错误输出。退出码本身不用于推断根因。

队列在模型清单、额度查询与执行开始时记录阶段。CLI 和 MCP 在读时计算耗时，终态冻结。响应解析和格式检查在成功提交前完成，失败由 `failed_at` 标记所在环节。结构校验失败的结果不对依赖开放，保留已取得的用量。没有模型内部心跳时不推测首 token 时间或自动终止长任务。
