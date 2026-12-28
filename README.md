# Agent Relay Local

面向 macOS / Linux 的本机异步任务中继工具，由主控负责任务拆分与结果验收，本工具负责本机异步队列调度与执行。使用 Go 1.27.1+ 标准库构建，无第三方依赖，编译为单个可执行文件，支持 CLI 与 MCP stdio 调用。更多架构细节见 [DESIGN.md](DESIGN.md)。

## 构建与测试

```bash
go build -o relay .
go test ./...
```

## 快速开始（离线演示，不消耗额度）

使用 `-demo` 进行离线演示，无需登录外部工具，也不消耗真实模型额度，可验证本地队列与后台执行流程：

```bash
./relay submit -demo "梳理本仓库模块边界"
# 将上一条命令返回的任务 ID 填入下方变量
id="替换为上一条命令返回的任务ID"
./relay list
./relay status "$id"
./relay result "$id"
```

## CLI 用法

```text
relay help
relay submit [-demo] [-transport cli|acp|auto] [-continue jobID] [-format text|json|go|edits] [-kind auto|light|standard|design|complex] [-model id] [-workspace dir] [-after id,id] [-file path]... [prompt]
relay plan [-demo] [-transport cli|acp|auto] [-continue jobID] [-format text|json|go|edits] [-kind auto|light|standard|design|complex] [-model id] [-workspace dir] [-after id,id] [-file path]... [prompt]
relay status <id>
relay list
relay result <id>
relay cancel <id>
relay retry <id>
relay accept <id>
relay compare CLI_ID ACP_ID
relay stats
relay gc
relay acp-probe
relay mcp
```

- **执行前预览**：`relay plan` 仅预览执行计划，不提交任务也不消耗额度；非交互场景调用 `plan` 需显式携带 `prompt` 参数，避免阻塞等待 stdin：
  ```bash
  ./relay plan -demo '离线演示预览说明'
  ./relay plan -kind complex '真实路径预览说明'
  ```
- **提交与依赖编排（真实调用示例，会消耗额度；如需离线演示请加 `-demo`）**：`-workspace` 为本机工作区绝对路径，用于同工作区串行锁及确定 `-file` 文件快照根目录，不传给模型；`-after` 指定前置任务 ID（逗号分隔），仅按前置任务的成功状态安排先后顺序，不会自动传递前置任务的结果：
  ```bash
  ./relay submit -workspace /abs/path/to/repo -file spec.md "分析接口契约"
  # 将上一条命令返回的任务 ID 填入下方变量
  id1="替换为上一条命令返回的任务ID"
  ./relay submit -kind complex -workspace /abs/path/to/repo -after "$id1" "产出修改建议"
  ```
- **协议探测**：执行 `./relay acp-probe` 仅做 ACP 协议握手协商探测，不运行任务、不消耗额度。
- **取消与恢复**：任务状态包括 `queued`、`running`、`succeeded`、`failed`、`blocked`、`interrupted`、`canceled`。取消、失败或强制中断的任务不会自动重放，且强制中断不保证远端不计费；可执行 `./relay cancel "$id"` 取消，或用 `./relay retry "$id"` 手动重试（会生成新的任务 ID，保留原记录；重试需要原输入，若原输入已清理则无法重试）。
- **验收、统计与清理**：成功任务可执行 `./relay accept "$id"` 显式验收（清理原输入，保留结果）；`./relay stats` 查看本地按模型聚合统计（含可用 Token）与目录字节占用（Antigravity 原生会话目录仅统计大小，绝不自动删除）；`./relay gc` 手动强制执行清理。结果过期后执行 `./relay result "$id"` 会报错。

## 多工程调度

默认从 4 个名额开始，按额度、内存压力和执行反馈动态调整，最多 8 个。用 `relay policy intent '速度优先'` 临时调整当前工程，`relay policy status` 查看设置。详见[批次隔离、权重与策略示例](SCHEDULING.md)。

## 通过 ACP 执行任务

新提交的 CLI 与 MCP 任务默认使用 `auto`。省略通道参数即可优先使用 ACP。选模与通道分别决策。升级前先等旧队列排空，重启常驻 MCP 客户端加载新版。

```bash
# 与旧版并行试用时，在当前终端单独指定队列，避免旧 worker 忽略 transport。
export RELAY_HOME="$HOME/.agent-relay-local-acp"
./relay acp-probe
./relay plan -transport acp -kind standard "检查版本差异"
./relay submit -transport acp -format json '返回包含 ok 为 true 的 JSON 对象'
./relay submit -transport auto -kind complex '分析输入材料中的并发时序'
```

| transport | 选择 |
|---|---|
| cli | 沿用原有 agy 单次命令。历史任务没有该字段时同样使用 CLI |
| acp | 只用 ACP，失败直接报告 |
| auto（默认） | 先走 ACP，只有提交提示前明确发现协议、必要方法或目标模型不支持，才用同一模型转 CLI 一次 |

`plan` 预览选模与额度，不启动 ACP 会话。执行时用独立的沙箱目录，默认按任务新建会话，只传文字和用户附加的文件快照，拒绝权限和工具请求。仅拼接当前会话的回复正文，不保存思考内容。收到完整结束信号后进入相同的格式验收。使用量未上报时记为未知。

通过 `status` 查看 `transport`、`progress.phase` 和终态的 `used_transport`、`fallback`。ACP 依次经过 `acp_setup`、`acp_prompt`、首个正文到达后的 `acp_streaming`。不持续写入每个片段。只有会话准备阶段有 45 秒时限。任务本身没有固定总时限。取消会尝试通知服务端并回收本地进程。权限被拒、响应异常、超时和取消均不会自动改走 CLI。发出提示后丢失连接可能已扣费，请先核实再决定是否手动重试。

### 继续会话与恢复

```bash
./relay plan -transport acp -continue "$previous_id" '沿用上轮结果，补充异常用例'
./relay submit -transport acp -continue "$previous_id" '沿用上轮结果，补充异常用例'
./relay compare "$cli_id" "$acp_id"
```

- CLI 的 `-continue` 和 MCP 的 `continue` 都填同一工作区上一轮的 Relay 任务 ID，要求显式选择 `acp`。只允许成功或中断的任务，同一轮不能并发续接。新任务重新核对模型和额度。普通 `-after` 只控制顺序。会话可能包含历史附件和提示，只在相同授权范围内使用。验收清理本地输入不会清理服务端历史。
- 握手期间遇到 EOF 最多重新连接一次。发出任务后断流时，队列尝试在新进程加载会话一次，不重发提示。看到 `session_reloaded=true` 表示会话可加载。缺少完整结束信号时仍标记 `interrupted`。确认后用该任务 ID 明确续接。原生会话或本地摘要已过期时，请重新建立任务。续接失败时不转 CLI，不会自动带着空上下文继续。
- 等待响应时连续 10 分钟没有协议消息会显示 `acp_quiet`，收到消息自动退出。只在状态变化时记录，静默不等于任务卡死，不自动取消。此检测无法判断持续产生事件但无实际进展的任务。
- `compare` 仅读取两个已成功且尚未 `accept` 的独立任务，要求同一工作区、模型、提示、格式，不含降级和续接。输出含排队的总耗时、可用时的通道执行耗时、用量及差额。未上报用量不按零计。正文只做逐字比较，空白差异也会影响 `identical_output`。比较命令本身不会再次调用模型。

## 交付检查和故障定位

```bash
./relay submit -format json '列出三个测试场景，返回 JSON 数组'
./relay submit -format go '生成一个包含 Sum 函数的 Go 文件'
./relay status "$id"
```

默认 `text` 要求有非空内容。`json` 要求单个非空对象或数组，拒绝重复键和额外文本。`go` 检查单文件语法和声明。失败会标为 `failed`、`failure=invalid_delivery`，不会放行依赖任务。通过格式检查仍须在目标仓库核对逻辑、编译、测试后再 `accept`。工具不会执行候选代码。

CLI 还支持 `relay submit -format edits -file a.go "给函数添加边界检查"`。交付为 1～64 项的 JSON 数组，每项只含字符串字段 `path`、`old`、`new`。只允许修改已附文件，旧片段在提交快照中必须唯一，各项不能重叠，拒绝无变化的替换。对 Go 文件额外检查内存中替换后的语法。此模式不写文件，采用前需复核工作区是否已经变化。MCP 不传文件，因此不支持 edits。

CLI 和 MCP 的状态包含 `progress.phase`、从提交起的 `elapsed_ms` 和阶段耗时 `phase_ms`。执行中可区分模型清单查询（models）、额度查询（quota）与下游执行（executing）。耗时按读取时刻计算，无周期心跳写盘。执行时长无法证明模型正在生成内容。出错时查看 `failed_at`、`failure` 和 `message`。老记录没有完整阶段数据。

仅模型清单及额度查询对超时和临时网络错误最多尝试三次，单次超时依次为 10、20、40 秒。登录错误、权限拒绝、额度不足和未知退出码需人工排查。不会因超时、格式不合格或下游异常自动重复推理。

## MCP Stdio 配置

通用 MCP 客户端 JSON 配置示例：

```json
{
  "mcpServers": {
    "agent-relay-local": {
      "command": "/abs/path/to/relay",
      "args": ["mcp"]
    }
  }
}
```

MCP 提供七个工具。

- `relay_policy` 设置或查询调度策略，详见[调度说明](SCHEDULING.md)。

- `relay_submit`：提交任务，支持入参：`continue`（可选，上轮 Relay 任务 ID）、`transport`（可选，cli / acp / auto）、`format`（可选，text / json / go）、`prompt`、`kind`、`model`（字符串），`demo`（布尔值，为 `true` 时执行离线演示、不消耗额度），`depends`（字符串数组，前置任务 ID 列表；仅按成功状态安排先后，不自动传递结果）。
- `relay_list`：列出任务。
- `relay_status`、`relay_cancel`、`relay_retry`、`relay_result`：均通过 `id` 查询或操作对应任务。

## 真实调用、调度与配额规则

- **前置条件**：真实执行路径需用户自行安装并登录 `agy`。ACP 探测（`acp-probe`）仅执行协议握手协商，不运行任务。
- **自动选模与配额**　CLI 与 MCP 默认 auto，按任务描述的中英文关键词分级。复杂实现（complex）优先 Carbon Medium，架构方案（design）优先 Carbon High。明确的“架构设计”“系统设计”等短语优先于并发、时序等关键词。常规任务（standard）优先 Neon High，摘要与归纳（light）优先 Neon Medium。可显式指定 kind 或 Gemini 模型。五小时和周额度取较小值，不超过 25% 时自动优先同系列 Medium，首选缺失时尝试同系列另一档。额度未知或不超过 10% 时阻断，显式指定的模型不可用时不替换。
- **后台调度与进程回收**：独立后台 worker 执行，初始并发数为 4，同一 `workspace` 默认串行；单任务最长运行时间不限。通过 worker 存活管道与独立短命监护进程回收下游进程组，在正常取消或 worker 崩溃后清理下游进程；多进程同时断电场景依靠后续清理仅处理可确认归属且未上锁的临时文件。取消、失败或强制中断均不自动重放，强制中断不保证远端不计费。
- **调度器写盘策略**　后台 worker 每 100ms 检查队列，不按轮询写心跳或日志，状态变化仍立即保存以保持崩溃恢复。状态文件采用紧凑 JSON，内容相同的 `active.json` 不重复替换。每个新归档终态通常仅写一条脱敏日志，累计新增量并入 `stats.json` 写入，`gc.json` 仅在实际清理时才更新。用户主动查询有可能触发过期清理、迁移或异常恢复。实际 SSD 写入量受文件系统和缓存策略影响，Antigravity 自身的写入另计。

## 安全边界与注意事项

- **明文存储与目录迁移**：数据以明文保存在 `RELAY_HOME`（默认 `~/.agent-relay-local`），仅适用于本机单用户信任边界。首次升级将从旧 `queue.json` 迁移为 `active.json`（仅活跃任务）、`history/`（按 ID 摘要）、`artifacts/`（分离终态输入输出）、`stats.json`（长期按模型聚合，含可用 Token）、`logs/`（轮转脱敏）及 `tmp`（私有临时目录）。**升级前务必先停止旧实例，切勿混用新旧版本。**
- **保留期与清理策略**：成功任务可 `relay accept <id>` 清理输入并保留结果；未验收或失败任务正文保留 7 天、摘要保留 90 天；日志上限 20MiB，历史预算 200MiB（容量压力下可提前清理），清理会保护活跃任务及所需依赖，无全机硬限制。采用按需节流清理，不承诺后台按点自动清理，需要立即回收可运行 `relay gc`；Antigravity 原生会话绝不自动删除。
- **数据外发**：真实调用会将提示及 `-file` 材料发送给模型，请勿传入密钥、凭证或敏感数据。
- **隔离与验收**：工作目录隔离及 `--sandbox` 不能保证完全隔离；主控负责任务拆分与结果验收，本工具不写回源码，输出结果须经人工或主控验收后再采用。
- **派工规范与授权**：尊重本机既有派工规范；若要求使用特定包装器，应先在 `-demo` 模式验证并遵循当地规则，真实调用不应绕过授权。

## 许可证

本项目采用 MIT 许可证，详见 [LICENSE](LICENSE)。
