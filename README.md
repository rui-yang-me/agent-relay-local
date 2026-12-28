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
relay submit [-demo] [-format text|json|go|edits] [-kind auto|light|standard|design|complex] [-model id] [-workspace dir] [-after id,id] [-file path]... [prompt]
relay plan [-demo] [-format text|json|go|edits] [-kind auto|light|standard|design|complex] [-model id] [-workspace dir] [-after id,id] [-file path]... [prompt]
relay status <id>
relay list
relay result <id>
relay cancel <id>
relay retry <id>
relay accept <id>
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

提供的 MCP 工具（保持原 6 个工具不变，不新增验收/统计/清理工具）：

- `relay_submit`：提交任务，支持入参：`format`（可选，text / json / go）、`prompt`、`kind`、`model`（字符串），`demo`（布尔值，为 `true` 时执行离线演示、不消耗额度），`depends`（字符串数组，前置任务 ID 列表；仅按成功状态安排先后，不自动传递结果）。
- `relay_list`：列出任务。
- `relay_status`、`relay_cancel`、`relay_retry`、`relay_result`：均通过 `id` 查询或操作对应任务。

## 真实调用、调度与配额规则

- **前置条件**：真实执行路径需用户自行安装并登录 `agy`。ACP 探测（`acp-probe`）仅执行协议握手协商，不运行任务。
- **自动选模与配额**　CLI 与 MCP 默认 auto，按任务描述的中英文关键词分级。复杂实现（complex）优先 Carbon Medium，架构方案（design）优先 Carbon High。明确的“架构设计”“系统设计”等短语优先于并发、时序等关键词。常规任务（standard）优先 Neon High，摘要与归纳（light）优先 Neon Medium。可显式指定 kind 或 Gemini 模型。五小时和周额度取较小值，不超过 25% 时自动优先同系列 Medium，首选缺失时尝试同系列另一档。额度未知或不超过 10% 时阻断，显式指定的模型不可用时不替换。
- **后台调度与进程回收**：独立后台 worker 执行，默认并发数为 2，同一 `workspace` 串行；单任务最长运行时间不限。通过 worker 存活管道与独立短命监护进程回收下游进程组，在正常取消或 worker 崩溃后清理下游进程；多进程同时断电场景依靠后续清理仅处理可确认归属且未上锁的临时文件。取消、失败或强制中断均不自动重放，强制中断不保证远端不计费。
- **调度器写盘策略**　后台 worker 每 100ms 检查队列，不按轮询写心跳或日志，状态变化仍立即保存以保持崩溃恢复。状态文件采用紧凑 JSON，内容相同的 `active.json` 不重复替换。每个新归档终态通常仅写一条脱敏日志，累计新增量并入 `stats.json` 写入，`gc.json` 仅在实际清理时才更新。用户主动查询有可能触发过期清理、迁移或异常恢复。实际 SSD 写入量受文件系统和缓存策略影响，Antigravity 自身的写入另计。

## 安全边界与注意事项

- **明文存储与目录迁移**：数据以明文保存在 `RELAY_HOME`（默认 `~/.agent-relay-local`），仅适用于本机单用户信任边界。首次升级将从旧 `queue.json` 迁移为 `active.json`（仅活跃任务）、`history/`（按 ID 摘要）、`artifacts/`（分离终态输入输出）、`stats.json`（长期按模型聚合，含可用 Token）、`logs/`（轮转脱敏）及 `tmp`（私有临时目录）。**升级前务必先停止旧实例，切勿混用新旧版本。**
- **保留期与清理策略**：成功任务可 `relay accept <id>` 清理输入并保留结果；未验收或失败任务正文保留 7 天、摘要保留 90 天；日志上限 20MiB，历史预算 200MiB（容量压力下可提前清理），清理会保护活跃任务及所需依赖，无全机硬限制。采用按需节流清理，不承诺后台按点自动清理，需要立即回收可运行 `relay gc`；Antigravity 原生会话绝不自动删除。
- **数据外发**：真实调用会将提示及 `-file` 材料发送给模型，请勿传入密钥、凭证或敏感数据。
- **隔离与验收**：工作目录隔离及 `--sandbox` 不能保证完全隔离；主控负责任务拆分与结果验收，本工具不写回源码，输出结果须经人工或主控验收后再采用。
- **派工规范与授权**：尊重本机既有派工规范；若要求使用特定包装器，应先在 `-demo` 模式验证并遵循当地规则，真实调用不应绕过授权。

## 许可证

本项目采用 MIT 许可证，详见 [LICENSE](LICENSE)。
