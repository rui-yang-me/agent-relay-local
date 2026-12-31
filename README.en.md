# Agent Relay Local

[简体中文](README.md) · English

Run Antigravity jobs asynchronously from a terminal or an MCP client. Relay keeps a local queue, shares capacity across projects, selects a Gemini model, and checks the response format. You decide what to send and which results to apply. Relay never applies proposed edits to your repository.

## Build and try it offline

On macOS or Linux, install Git and Go 1.27.1 or later. The Relay binary uses only the Go standard library. You can run the demo without Antigravity credentials.

```sh
git clone https://github.com/rui-yang-me/agent-relay-local.git
cd agent-relay-local
go build -o relay .
./relay plan -demo "Summarize a test report"
./relay submit -demo "Summarize a test report"
```

Copy the `id` from the JSON response. Submission returns immediately. Check the state before reading the result.

```sh
id="PASTE_JOB_ID_HERE"
./relay status "$id"
# Once the state is succeeded
./relay result "$id"
```

The demo exercises the queue without calling a model. For development, run `go test ./...` and `go vet ./...`. To use Relay from another project, put the binary on your PATH or use its absolute path.

## Run a real job

Install the Antigravity CLI (`agy`) and sign in. Run these checks from the same account and environment that will run Relay.

```sh
agy models
agy usage --json
./relay acp-probe
./relay plan -kind standard "Review the README for missing setup steps"
```

The probe checks the ACP handshake. The plan queries model availability and quota without sending a task prompt. Neither command verifies the quality of a model response.

**Real submissions consume quota and send the prompt and attached files to the provider.** Remove secrets and sensitive data first. The following example uses the public README in this repository.

```sh
./relay submit -workspace "$PWD" -file README.md -format json \
  'Return a JSON object with a "requirements" array listing the build prerequisites.'
```

Use the new job ID with `status` and `result`. The workspace sets the snapshot root and scheduling scope. Attach each input with `-file`. The model receives the snapshots you supply and does not get an interactive shell in your repository.

### Review and accept

| Format | What Relay checks |
| --- | --- |
| `text` (default) | Nonempty response |
| `json` | One nonempty object or array, no duplicate keys or surrounding prose |
| `go` | Syntax and declarations in a single Go source file |
| `edits` (CLI only) | 1–64 replacements with string fields `path`, `old`, and `new`. Each original fragment must be unique in an attached file. Replacements cannot overlap or be empty changes. Relay checks the resulting Go syntax in memory. |

A successful job has passed format checks. Review the logic, compare the current files with the submitted snapshots, and run your own tests before adopting any changes. Then run `./relay accept "$id"` to remove the stored input and retain the result. This also removes the input needed for a retry.

## Model selection and quota

The default `-kind auto` classifies the prompt using English and Chinese keywords before attaching files. Use an explicit kind when you know the task better.

| Kind | Default preference with more than 25% remaining |
| --- | --- |
| `light` | Helium Medium for small fixes, test additions and summaries |
| `standard` | Helium High for single-module work |
| `multi` | Neon High for cross-module implementation |
| `multi` | Neon High for cross-module implementation |
| `complex` | Carbon Medium for concurrency, state machines, and root cause analysis |
| `design` | Carbon High for architecture and trade-offs |

Standard tasks fall back to Neon Medium. Explicit model selection is subject to live availability and quota checks.

Relay uses the lower of the five-hour and weekly Gemini balances. At 25% or less, automatic routing prefers Medium. If the balance is unknown or at most 10%, Relay blocks inference. An explicit model must be available and still passes the quota check. Preview it with `./relay plan -model gemini-4-hydrogen-high "Review this sample"`. See [local benchmark results (Chinese)](MODEL_BENCH.md) for the measurements behind the short-task rule.

## Work across projects

Use the same Relay version and `RELAY_HOME` for all projects that share a concurrency budget. Git worktrees and subdirectories share the Git common directory as their project identity. Outside Git, Relay uses the canonical directory. Set `-project` or `RELAY_PROJECT` to group jobs manually.

Relay starts with four slots, can grow to eight, and normally allows at most two Carbon jobs. Jobs in one workspace run serially by default. Independent snapshots can overlap. For proposed changes, declare every target with `-target`. The edits format reserves attached files automatically. Reservations expire when jobs finish and cannot prevent outside edits.

```sh
./relay list -here
./relay stats -here
./relay policy status
./relay policy set -mode background -max-concurrency 2 -ttl 30m
./relay submit -demo -snapshot -batch review -batch-max 2 "Review the parser"
./relay submit -demo -snapshot -batch review -batch-max 2 "Review the scheduler"
./relay policy pause
./relay policy resume
```

Policies default to the current project and expire after two hours unless you set a TTL or use `-persist`. Use `-global` for shared settings. Modes are `auto`, `performance`, `economy`, and `background`. They affect scheduling, not model selection. Prefer explicit flags in English. The `policy intent` parser recognizes selected Chinese phrases.

Use `-after "$id"` for a same-project dependency. It waits for success without forwarding the previous response. Use `-transport acp -continue "$id"` to continue a successful or interrupted ACP session in the same workspace. A running ACP job with an established session accepts one queued follow-up. It inherits the active model by default and runs only after success. It cannot interrupt a turn. Explicit -model requires an exact agy models ID and a matching quota group. Keep the same data permissions because earlier attachments may remain in the session.

## Transport and recovery

- **auto** defaults to ACP. Relay can fall back once to CLI with the same model if it detects an unsupported protocol, required method, or model before sending the prompt.
- **acp** requires ACP. **cli** uses a single Antigravity CLI invocation.
- Check `progress.phase`, `used_transport`, `fallback`, `failure`, and `message` in the status response. An `acp_quiet` phase means ten minutes without protocol messages. Setup has a 45-second limit. There is no fixed overall task deadline.
- A disconnect after submission may still consume quota. Relay does not resend the prompt automatically. Inspect the result before using `./relay retry "$id"`, which creates a new job. Use `./relay cancel "$id"` to request cancellation.
- A failed format check produces `invalid_delivery` and prevents dependent jobs from running. For matched, successful CLI and ACP jobs, run `./relay compare "$cli_id" "$acp_id"` before accepting either job.

## Connect an MCP client

Add the following entry to your client's MCP configuration. Replace the executable path and restart the client. Make sure its environment can find `agy`.

```json
{
  "mcpServers": {
    "agent-relay-local": {
      "command": "/absolute/path/to/relay",
      "args": ["mcp"]
    }
  }
}
```

Start with `relay_submit` and arguments `{"demo":true,"prompt":"Check the queue"}`. Poll `relay_status` with the returned ID and read `relay_result` after success. The other tools are `relay_list`, `relay_cancel`, `relay_retry`, and `relay_policy`. MCP does not attach local files. Use the CLI for file snapshots and edits.

## Storage and upgrades

Relay stores plaintext data under `~/.agent-relay-local` by default. Treat the directory as private to one trusted user. Project aliases do not provide access control. Unaccepted or failed job bodies typically expire after seven days and summaries after 90 days. Storage pressure can shorten retention. Use `./relay stats` to inspect usage and `./relay gc` to run cleanup. Relay does not delete native Antigravity sessions.

Drain the queue and stop older workers before upgrading. Restart long-running MCP clients. To test a candidate alongside an existing installation, set a separate `RELAY_HOME` for that shell. Separate queues do not coordinate concurrency and can still consume the same provider quota.

## License

[MIT](LICENSE)

## Candidate task controls

Use a separate `RELAY_HOME` for the candidate. Do not mix worker versions. Start with an explicit ACP job. For MCP, use `relay_control` with the same field names, an `action` verb and a `text` body.

```bash
./relay send -id "$id" -key a -mode queue 'Check reconnects'
./relay send -id "$id" -key b -replace a 'Only check authentication on reconnect'
./relay messages -id "$id"
./relay pause -batch verify
./relay resume -project here -batch verify
./relay clear -id "$id"
./relay send -id "$id" -key fix -mode steer 'Stop the old approach and review only'
./relay cancel -id "$id"
```

The caller chooses intent without a classifier. Ordinary additions use auto or queue, in order. Reuse a key only for an identical retry. Replace only a pending key. Do not mix pending mail and legacy continuation. CLI-backed jobs cannot receive mail. Use cancel for withdrawal of permission. For an urgent correction explicitly request steer and report rejection, never silently queue it. Steer requires an active ACP prompt with no other pending mail. It waits for the original cancelled response and process cleanup before loading the session. Unknown outcomes require human review before resubmission. Retry cannot replay a steered job.

Pause drains the current turn. Resume releases queued work. Clear drops unsent messages. Batch selection defaults to the current project. Select a project with here or its submission alias. Group controls apply to current active jobs only. Receipts hide bodies and report pending, sending, delivered (validated response), stopped, superseded, canceled or unknown. Result returns only the last successful turn. Limits per job are 64 pending, 256 historical messages, 32 KiB each and 256 KiB total.

### Candidate diagnostics

The worker uses RELAY_MODEL_POLICY for live routing. Legacy shadow settings are ignored. stages_ms omits unknown times. accepted_at requires explicit acceptance. Coalescing is limited to concurrent preflights in one worker. Per-channel upstream failures can open a 60-second circuit with a single recovery probe. Isolated and repo plans allow at most two implementation rounds, then require human review.

### Candidate delivery checks

Use isolate or repo for development and rebuild the offline checker image. Managed generations stay pending until the plan passes. Go checks require explicit PASS evidence for the selected top-level tests. Missing or skipped tests block release. A Node syntax check alone does not exercise business behavior. At most one eligible repair receives deduplicated failure feedback capped at 1800 bytes. Pending, rejected and superseded jobs cannot release results, dependencies or acceptance. Rerun the plan after an interrupted check. Review the verified snapshot before accepting. Ordinary submissions and historical success counts describe generation, not a verified build.

Concurrent processes sharing a private home and equivalent environment may join live quota and model discovery only. No persistent response cache or automatic inference replay. Inspect delivery and wait_advice on status/list.

### Cross-language candidate

Run `relay verify -suggest FILE...` on selected manifests and CI files to discover commands locally. This is a conservative suggestion list, not a CI interpreter. Review the actual scripts. Use `sh scripts/build-verify-image.sh LOCAL_LINUX_IMAGE_ID` to add /check to a trusted, pre-provisioned toolchain (Docker legacy builder), or copy the static Linux checker into your image. Pin the resulting ID.

Run `relay verify plan.json` with image, files, build and test argv arrays, and format (go verbose, unittest, pytest, tap, or marker with a separate exact marker line). This defaults to checks only. For isolated edits add task and targets. Up to two generation attempts share one owner and rerun both stages. Only selected files are included (256 text files, 128 KiB combined) and sent to the model in edit mode. Each stage has a 32 KiB output limit. Tools run offline and share a disposable working directory. Treat plans as trusted operator input. A verified snapshot still needs review. See README.md for a sample.

### Candidate preflight and scheduler diagnostics

The worker runs discovery and usage in parallel. It keeps successful model lists for at most five minutes and usage for up to 15 seconds if Gemini headroom exceeds 25%. Entries are process-local, keyed by environment digest and query. Switching login in place within one profile requires a fresh worker after current jobs finish. The quota stage measures residual wait after discovery. The dispatch write captures observed wait_ms and up to eight capacity_changes. These are diagnostic only. Wait segments overlap existing dispatch totals and may be lost across restart before dispatch.
