# Relay 本地候选版选模验证

2026-12-28 在本机用加入 Hydrogen 支持的候选二进制实测。只向 Antigravity 发送合成题，显式固定模型和 ACP。之后据此调整自动选模。全局版本未替换。

## 实测结果

序号题含九组回绕、重复、乱序与半区间边界。第三批要求审查一段 Go 风格代码，判断九组输入是否违反显式选模、可用性和额度规则。只解析返回的整数数组，不执行生成代码。

| 批次 | 模型 | 得分 | Relay 总耗时（秒） | 执行阶段（秒） | 输入 token | 输出 token |
|---|---|---:|---:|---:|---:|---:|
| 序号串行 | Hydrogen High | 9/9 | 25.58 | 13.12 | 14239 | 1998 |
| 序号串行 | Neon High | 9/9 | 35.62 | 22.72 | 13532 | 2908 |
| 序号串行 | Carbon Medium | 9/9 | 34.69 | 22.57 | 13528 | 1447 |
| 序号并发 | Hydrogen High | 9/9 | 36.13 | 11.16 | 14242 | 2002 |
| 序号并发 | Neon High | 9/9 | 45.57 | 20.96 | 13533 | 2745 |
| 序号并发 | Carbon Medium | 9/9 | 32.59 | 19.78 | 13530 | 1346 |
| 审查并发 | Hydrogen High | 9/9 | 45.86 | 22.11 | 14393 | 4405 |
| 审查并发 | Neon High | 9/9 | 61.58 | 37.02 | 13689 | 4725 |
| 审查并发 | Carbon Medium | 9/9 | 34.23 | 22.60 | 21393 | 1785 |

9 次均成功，未观察到限流、重发或通道降级。总耗时从入队算至终态，包括排队与模型、配额查询。执行阶段取任务记录 execution_ms，包含 ACP 初始化。序号串行三次总耗时之和 95.89 秒，含批间检查从首次入队到最后结束共 158.84 秒。两批并发从首个入队到最后结束分别为 45.58 和 61.60 秒。按约 2 秒一次的状态采样，三者同时处于 ACP 提示或输出阶段的共同区间分别约 4.03 和 4.00 秒。调度先做单个额度探测，启动次序会影响端到端排名。

Gemini 共享额度，五小时和周余量分别从 93.16%、63.44% 变到 92.83%、63.31%。两批并发的前后读数分别下降约 0.041、0.010 个百分点及 0.009、0.002 个百分点。串行期间读数出现回升，可能有延迟和其他用量，不能归到单个模型或由此推算费用。

## 候选策略

- 标准任务、输入至多 1024 字节、没有声明写目标或续接、余量超过 25%，且指定 JSON 格式，或普通文本以审查、Review 或明确的仅返回 JSON 提示开头时，优先 Hydrogen High。缺失时按 Neon High、Neon Medium 选择。两道短题均在此长度内，阈值是保守试用范围。
- 其他常规任务按 Neon High、Neon Medium 选择。轻量任务或余量不超过 25% 时先 Neon Medium，再 Neon High。两档都缺失时才尝试 Hydrogen High。复杂和设计任务仍限 Carbon 系列，分别首选 Medium 和 High，余量不超过 25% 均先 Medium。未自动引入未经实测的 Hydrogen Medium。
- 仅在发送前按可用清单选择。显式指定不替换，额度未知或不超过 10% 阻断。失败、限流或输出不合格不自动重发。Carbon 并发限制保留。
- Hydrogen 三次执行时间均短于 Neon，合计 token 为 51279 和 51132，未显示节省。Carbon 合计 53029。短题样本不足以评价大补丁、复杂架构、长上下文或持续负载。

## 复验

使用已获授权的候选版绝对路径。每条命令各发三次真实请求，消耗共享额度。先核对全局队列、权限及资源，避免与其他工作重叠。每轮使用独立 RELAY_HOME 和空工作目录，打印隔离路径、任务 ID、配额、阶段、分数和用量。脚本的 seconds 含轮询，progress.elapsed_ms 为 Relay 计时。缺失用量保持未知。核对任务后在对应 RELAY_HOME 执行 accept 和 stats -here。

```sh
python3 -B -m unittest discover -s scripts
python3 scripts/model_bench.py /path/to/candidate/relay --serial
python3 scripts/model_bench.py /path/to/candidate/relay --parallel
python3 scripts/model_bench.py /path/to/candidate/relay --parallel review
```
