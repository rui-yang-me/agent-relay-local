# Agent Relay Local

简体中文 · [English](README.en.md)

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

- CLI 的 `-continue` 和 MCP 的 `continue` 都填同一工作区上一轮的 Relay 任务 ID，要求显式选择 `acp`。已建立 ACP 会话的运行中任务也可追加一轮，默认沿用当前模型，当前轮成功后才发送。不会实时打断当前轮。当前轮失败、取消或中断时追加任务会被阻塞。成功或中断后仍可手动续接。同一轮不能并发续接。新任务重新核对模型和额度。显式 -model 使用 agy models 精确 ID，按对应额度组检查，自动选模范围不变。普通 `-after` 只控制顺序。会话可能包含历史附件和提示，只在相同授权范围内使用。验收清理本地输入不会清理服务端历史。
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
- **自动选模与配额**　CLI 与 MCP 直接选模。简单修复和补测试用 Helium Medium，单模块用 Helium High，跨模块用 Neon High，并发用 Carbon Medium，架构设计用 Carbon High。额度不超过 25% 优先中档，不超过 10% 停派。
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

### 本地候选功能：隔离执行 Go 任务

在 Relay 源码目录构建。使用与 Docker 架构匹配的官方 Linux Go 压缩包和独立核对的 SHA256。只使用自己构建的镜像 ID。无需替换全局命令。

```sh
candidate=$(mktemp -d)
go build -o "$candidate/relay" .
image=$(sh scripts/build-isolated-image.sh "$archive" "$sha256")
RELAY_TEST_IMAGE="$image" go test -count=1 -run TestOfflineIsolate .
```

切到目标 Go 模块根目录，按派工规则先核对额度、策略和在途任务。以下是光哨维护告警示例。

```sh
"$candidate/relay" isolate -image "$image" -rounds 2 \
  -file go.mod -file 2-sentinel-os/osline/paths.go \
  -file 3-platform/maintenance/paths.go -file 3-platform/maintenance/paths_test.go \
  -red 3-platform/maintenance/paths_test.go -target 3-platform/maintenance/paths.go \
  '修复重复路径导致单个零件被判为公共故障的问题。忽略空白节点，保留在线反证。'
```

- 仅列出可以交给模型的现有 Go 文件及 go.mod。选中的源码和部分测试输出会传给 Antigravity。禁止包含凭据、现场配置和敏感日志。
- Relay 每轮检查派工规则，自动选模并经队列请求结构化补丁。可选的 -red 要求基线通过，只允许在已有测试末尾追加 Test 函数，必须复现失败。实现阶段测试文件冻结，最多尝试 1 到 2 轮。
- 补丁合入私有临时副本。每次检查用全新断网、非 root、只读根目录的容器，源码通过标准输入传入，无宿主挂载。仅运行固定的 go test ./...，关闭 CGO，不下载依赖。模型没有主机命令权限。依赖须在所选快照或标准库内。
- PASS 仅代表快照检查通过。按输出的 candidate 路径核对差异和 job 记录，检查测试是否有效，再决定是否采用。原文件有变化时停止验收。候选目录在成功或失败后都保留，评审完请删除。不会自动写回、提交或部署。

### 本地候选版第二轮：repo

`relay repo /绝对路径/plan.json` 在 Git 工作树根目录运行。先用 `CheckOnly: true` 复现基线。改为 false 后会向 Antigravity 发送授权的文件、任务描述和对应的失败摘要。计划须由操作者编写和审阅，不能直接运行外部提供的计划。不要在含有凭据或现场资料的项目上使用。

```json
{
  "Image": "sha256:用本地构建得到的64位十六进制镜像ID替换",
  "CheckOnly": true,
  "Package": "./2-sentinel-os/internal/sos",
  "ExtraTests": ["TestCapBoot", "TestSettings"],
  "JS": ["sim-workbench/field-timeline.js"],
  "Rounds": 2,
  "Jobs": [
    {"Name":"lidar","Files":["2-sentinel-os/internal/sos/capability.go"],
     "Targets":["2-sentinel-os/internal/sos/capability.go"],
     "Tests":["TestLidarNet"], "Task":"核对并修复雷达能力状态判断"},
    {"Name":"settings","Files":["2-sentinel-os/internal/sos/tickets.go"],
     "Targets":["2-sentinel-os/internal/sos/tickets.go"],
     "Tests":["TestRelaySettingsEvidence"], "Task":"拒绝混入未知模式的灯效列表"}
  ]
}
```

以上示例要求已跟踪对应测试，包括额外的验收用例 TestRelaySettingsEvidence。使用自己的计划时按实际项目替换。仅检查前端可省略 Package 和 Jobs。CheckOnly 不派工。

- 在本机用 `sh scripts/build-repo-image.sh Go压缩包 SHA256 Linux基础文件系统压缩包 SHA256 Node压缩包 SHA256` 构建。三个归档需来自可信渠道，使用 Docker 原生架构的 Linux Go、带 glibc 和 libstdc++ 的 Ubuntu Base、含 package/bin/node 的 node-linux 包。宿主须有可信 npm CLI 和 Go。镜像构建不访问网络，记录返回的镜像 ID。
- 取 Git 已跟踪文件的工作区内容，包含未提交编辑，排除未跟踪文件、链接和敏感路径。只在临时目录生成候选。仅将 Files 中的文本作为模型上下文，不向模型共享整仓或本机缓存。此模式没有向项目写回的步骤。验收后自行清理临时目录。
- GoCache 默认 ~/go/pkg/mod。按 go.sum 选择对应依赖，容器内使用本地 file 代理和只读模块模式。运行一个 Go 包的具名用例，包含其编译依赖。测试未执行、跳过或未通过不计为通过。CGO、联网拉取、私有凭据、需要宿主设备的用例不支持。
- NpmCache 默认 ~/.npm。对根目录有 package-lock.json 的项目按 SHA512 提取缓存内容，断网执行 npm ci，禁止安装脚本。JS 列出的文件执行 node --check，后缀 .test.js 的文件还执行 node --test。不运行任意 shell、浏览器或构建脚本。离线缓存缺失时应先由操作者在可信环境准备依赖。
- 同轮只允许独占修改文件，阶段内所有交付校验通过才整合。联合回归失败按测试名或编译错误定位，归属不明时停止；最多两轮。成功后需要独立评审。模型输出不获得主机命令权限。容器使用独立 tmpfs、非 root、只读根目录、禁网，不挂载宿主目录。

## 本地候选版的任务控制

用候选版启动新任务，指定独立的 `RELAY_HOME`，避免与旧版工作进程混读消息。以下命令假设 `id` 指向当前工程的活动 ACP 任务。

```bash
./relay send -id "$id" -key step2 -mode queue '再检查断网恢复'
./relay send -id "$id" -key step3 -replace step2 '只检查断网后的重新认证'
./relay messages -id "$id"
./relay pause -batch verify
./relay resume -project here -batch verify
./relay clear -id "$id"
./relay send -id "$id" -key correction -mode steer '停止原方向，改为只读分析'
./relay cancel -id "$id"
```

- MCP 使用 `relay_control`，参数与 CLI 同名，动词放在 `action`，正文放在 `text`。原有 `relay_cancel`、`-continue` 仍可用。不要同时给同一任务派两种续接。
- 主控依据用户明确意图选择动作。普通补充用 `auto` 或 `queue`，按序逐轮执行。每次使用稳定的唯一 key，同键同内容重试不重复投递。仅用 `replace` 显式覆盖待发项。任务未建立 ACP 会话时请用显式 ACP 任务排队。CLI 后端不支持追加。
- 用户要求停止即取消。紧急改向显式用 `steer`，未获受理须报告，不能自动改成排队。涉及撤销授权时直接取消。Relay 不调用分类模型，也不会从正文猜测停机意图。
- `pause` 允许当前轮结束，暂停后续派发。`resume` 恢复待发任务。`clear` 只清理未发送项，停止确认期间拒绝清空。批次默认限当前项目，项目选择用 here 或提交时的别名。批量操作只匹配现有活动任务，不限制以后提交。
- `messages` 展示序号、键及状态，隐藏正文。`pending` 表示未发，`sending` 表示已预留本轮，`delivered` 表示回包通过校验。其余状态有 stopped、superseded、canceled 和 unknown。任务结果仅返回最后成功轮。每个任务最多 64 条待发、256 条历史，正文单条 32 KiB、合计 256 KiB。
- `steer` 需要正在执行的 ACP 提示且没有其他待发项。只有收到原轮 cancelled 且进程回收后才加载原会话，发下一轮。无法确认时转 interrupted，先核对副作用，不自动重发。取消无法撤销已发生的行为。已纠偏任务要用修正后的要求新建，避免重放旧指令。

### 候选版的选模与验收

- 可选 RELAY_MODEL_POLICY 对新 worker 直接生效，例如 `{"version":1,"light":["gemini-helium-medium"],"standard":["gemini-helium-high","gemini-4-neon-medium"]}`。旧观察配置不生效。
- stages_ms 分开记录首次依赖等待、派发等待及实际执行各阶段。跨进程使用墙钟，执行内用单调时钟并在任务收尾合并。字段缺失表示未知。ACP 首次可见文本后转 acp_streaming。accept 表示操作者采纳，accepted_at 单独记录，不能用进程成功率代替采纳率。
- 同一 worker、同一登录上下文仅合并同时进行的相同预检，结束即失效。推理不合并。不同 CLI 进程、账号切换不共享结果。连续三项不同任务在 30 秒内同通道同类网络故障或限流会冷却 60 秒，再试一个新的合规任务。支持 ACP 错误 data.retry_after 整数秒。任务自身失败不重放，鉴权错误需处理登录。通道冷却为进程内状态，原有调度降载机制保留。
- repo 和 isolated 只在原快照与既定范围内允许一次返工。evidence 记录离线测试、补丁生成及应用，最终仍待人工评审。风险关键词只辅助拦截，不能取代权限边界。
- 普通任务等待超过 60 秒且其他项目已有性能任务时，可以竞争已有的性能并发额度。压力、全局上限、额度、项目限制和写冲突检查继续生效。详见 [试验记录](HELIUM-TRIAL.md)。

### 本地候选版的交付判定

开发任务使用 `relay isolate` 或 `relay repo`，并用本版源码重新构建检查镜像。模型返回补丁后先显示 pending。检查器在断网容器内运行计划，Go 测试必须编译并明确通过指定顶层用例，缺失、跳过、日志证据不足均不放行。repo 的 Node 步骤按计划检查语法或执行 .test.js，单纯语法检查不能证明业务正确。普通 submit 没有检查计划，生成成功仍以 delivery=candidate 或 generated 表示。旧统计中的 succeeded 反映传输状态，不等同验收。

- 可归因的编译或测试失败最多自动返工一次。只反馈相关错误，去重后最多 1800 字节。基础设施错误、敏感输出、源码变动或范围不明时转人工复核。
- 用 status 或 list 查看 delivery。superseded 为被返工替代，rejected 为未通过。以上状态和 pending 均不可取结果、accept 或作为下游依赖。中断后保留未验证状态，重新执行原计划，不裸重试。verified 表示当前隔离快照通过，需审查候选目录再手动 accept，不自动合入源仓库。
- 同一私有目录和相同运行环境的并发进程可合并正在进行的模型与额度查询。结果不落盘、不跨批缓存，不复用推理。等待异常可见 wait_advice，提示排队、预检、会话建立、首输出或静默阶段，不自动重复派发。

### 跨语言验证与自动返工（候选版）

在目标工程根目录执行。先用 `relay verify -suggest package.json Makefile .github/workflows/ci.yml` 提取建议，只传实际存在的相对路径。支持常见项目清单、GitHub Actions 和 GitLab CI 的部分命令。建议只读，本地解析，不执行完整流水线，不把隐藏 CI 文件发给模型。请先核查脚本内容、选定工具链和需要执行的步骤。没有匹配项时用工程已有的命令显式填计划。

使用 `sh scripts/build-verify-image.sh 本地工具链镜像ID` 为受信任的 Linux amd64 或 arm64 镜像加入本版 /check。此脚本依赖 Docker 兼容的传统构建器。也可在内部工具链镜像中直接 COPY 同架构静态编译的 cmd/relay-go-check 到 /check。使用生成的本地镜像 ID，绝不使用浮动标签。Go 专用镜像仍可由 scripts/build-isolated-image.sh 构建。依赖和编译器必须已在镜像内，运行时不拉取、不挂载宿主目录。

举例，在光哨 ops/check 目录，用 `relay verify /安全目录/budget.json` 执行以下计划。将 image 替换为前一步所得的 sha256 ID。

```json
{
  "image": "sha256:<64位十六进制摘要>",
  "files": ["camera_budget.py", "test_camera_budget.py"],
  "build": ["python3", "-m", "py_compile", "camera_budget.py"],
  "test": ["python3", "-m", "unittest", "test_camera_budget"],
  "format": "unittest"
}
```

- 默认仅验证，不调用模型。要在独立副本生成补丁，增加 task、targets（仅列待改源码）和可选 rounds（含首轮，默认 2，最多 2）。检查计划属于可信操作输入，不能将模型回复或未经审查的 CI 直接当作计划。开发模式中 files 中的内容会作为模型上下文。只选获授权的无敏感文本文件，单计划最多 256 个文件、合计 128 KiB，同一计划只有一个责任任务。大型工程可调用已封装的构建入口或用原有 repo 命令。
- build 和 test 为参数数组，在同一临时容器按序运行。可调用 make、npm、python3、go 等工具或现有构建脚本。文本快照不保留可执行位，用解释器显式运行脚本。编译输出与测试证据分开，各阶段最多 32 KiB，单轮最长 8 分钟。两个进程都需成功，测试还需匹配 go（详细输出）、unittest、pytest、tap 或 marker。marker 需指定独立完整行，适合已有自检程序，只证明该行出现，不证明覆盖率。
- 基线失败与候选失败按来源记录 compile 或 test。仅向本任务传递压缩诊断。工具缺失、无用例、缺少通过证据、源码变化或检查器异常均终止，不为这些情况追加推理。报错再跑时检查 stdout 的 evidence 记录与退出码。验证通过只代表所列快照及所选测试，审查候选目录后再合入。直接 submit 不会隐式执行项目脚本。

复验命令为 `python3 scripts/check_verify.py 候选版绝对路径 Go检查镜像ID Python检查镜像ID`，在 Relay 仓库根目录执行。该脚本只对选定 Go 和 Python 模块运行验证，不提交推理任务。包含零用例、跳过、工具缺失、构建伪通过、失败退出码和超量输出反例。对使用独立测试框架的项目，优先让项目脚本在真实测试通过后输出唯一 marker，勿把通用成功提示当作证明。

### 候选版预检与调度观测

同一运行进程中，模型列表最多缓存 5 分钟，Gemini 余额高于 25% 时额度最多缓存 15 秒，均从查询开始计。模型和额度并行获取，原有 models 与 quota 阶段合计代表预检等待，quota 单项仅表示模型查询后仍需等待的时间。缓存仅在内存，按进程环境摘要隔离，不缓存推理。切换同一配置目录内的登录身份时，应等待已有工作结束后启用新 worker。单次 CLI 进程之间没有热缓存。

任务开始时将观测到的等待分段写入 wait_ms，单位毫秒。capacity_changes 最多记录近 8 次并发上限和原因，反映该任务在全局窗口、配额和内存约束下的上限，工程、批次和模型另有独立限制。等待只计入第一个阻塞条件。两者均随既有任务记录保存，worker 重启前尚未落盘的等待不可恢复。不要把 wait_ms 与 stages_ms.dispatch 相加。
