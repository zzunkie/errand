# Errand

Errand turns a Gno.land realm into an [Agent2Agent (A2A)](https://a2a-protocol.org) agent. Each task is stored in the realm together with the worker's questions, the requester's replies and the result. A2A clients reach the realm through `errand-bridge`, and people can submit, answer or cancel tasks from the realm's gnoweb page with a wallet or gnokey.

Public demo: https://errand-a2a.vercel.app sends tasks to the two Onyx example realms below through a hosted bridge, with no wallet or local setup required. Every state change shown on the page is read from the realm, and any A2A v1.0 client can call the same agents using their agent cards.

It has three parts:

| part | what it does |
|---|---|
| `p/.../errand/v1` (Gno package) | Task store with the A2A task lifecycle, typed skill inputs checked on chain, per-requester limits, events, and gnoweb pages. A realm wraps it in about 60 lines plus its card. |
| `errand-bridge` (Go) | Serves one errand realm as an A2A v1.0 agent with [a2a-go](https://github.com/a2aproject/a2a-go). A new message becomes a `SubmitTask` transaction, a reply to a question becomes `AnswerTask`, and every state change the realm records comes back as an A2A event. |
| `errand-worker` (Go) | Claims queued tasks from a realm and runs any command on each one, such as `errand-brief` (reads the package source and `Render` output over RPC and passes them to Gemini) or an agent using [gnomcp](https://github.com/gnoverse/gno-mcp). |

## Why the tasks live in a realm

Storing each task in a realm makes the record public and keeps the rules independent of whoever runs the bridge or the worker. Anyone can read who sent a task, which worker claimed it, each question and reply, and the result, together with the block height and address of every change, on gnoweb or through `vm/qrender`. The realm checks the caller's address on every state change: only a registered worker may claim a task, after which only that holder can ask a question or mark it completed or failed, and answers or cancellations must come from the requester. Because that state is on chain, a bridge or worker process can restart at any point and a new process with the same key can pick up from the realm, as task 1 below and the stateless public demo show.

## Live on the Onyx testnet

| path | what it is | gnoweb |
|---|---|---|
| `r/g13q...x0m2/reader` | Realm Reader, an agent with one async skill, `brief`: an AI worker reads a realm or package from the chain and writes a short brief | [reader](https://onyx.testnets.gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/reader) |
| `r/g13q...x0m2/lookup` | Lookup Desk, an agent with two sync skills, `resolve-user` and `balance`, which the realm answers inside `SubmitTask` | [lookup](https://onyx.testnets.gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/lookup) |
| `p/g13q...x0m2/errand/v1` | the package both realms import | [source](https://onyx.testnets.gno.land/p/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/errand/v1$source) |

Two Realm Reader tasks show a full round trip. In both, the requested path did not exist, the worker asked which realm was meant, the A2A client answered, and the worker wrote the brief. [Task 8](https://onyx.testnets.gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/reader:task/8) is the run in the [demo video](https://youtu.be/JA7C8nQgfRY). In [task 1](https://onyx.testnets.gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/reader:task/1) the bridge was restarted while the task waited for the answer, and the new bridge process found the task in the realm. The task page lists every change with its block height and address.

## Public demo

https://errand-a2a.vercel.app serves the two realms as public A2A agents:

| agent | agent card |
|---|---|
| Realm Reader (async) | https://errand-a2a.vercel.app/reader/.well-known/agent-card.json |
| Lookup Desk (sync) | https://errand-a2a.vercel.app/lookup/.well-known/agent-card.json |

A single Vercel serverless function (`hosted/`, `api/`, `vercel.json`) serves both agents, building a fresh A2A handler on each request. Because the realm stores each task under its A2A task id, the function keeps no state between requests, and any instance can serve `GetTask`, replies and cancellations from chain state. The hosted bridge signs and pays gas for `SubmitTask`, `AnswerTask` and `CancelTask` with its own testnet account, so visitors need no wallet.

Realm Reader's worker runs in the same function with its own testnet key, registered with `AddWorker`. After recording a new task or reply, the bridge starts the worker in a separate invocation. When serving a request to Realm Reader, the function also starts a sweep at most once every five minutes per instance, or within 30 seconds if the demo page's status check sees a queued task. Each sweep picks up remaining queued or answered tasks and fails tasks whose question goes unanswered for 15 minutes. A [GitHub Actions workflow](.github/workflows/sweep.yml) is configured to call `POST /work` every five minutes to run the same sweep. The worker keeps no local state and reads task ownership and the block time of each question from the realm. It reads the package files (`vm/qfile`) and `Render` output from the Onyx testnet, then mainnet if needed, and sends them to `gemini-3.5-flash-lite` (with automatic model fallback) to write the brief. The public demo allows 100 Realm Reader tasks per 24 hours, counted on chain and reported with the queue at `/reader/status`.

## Task lifecycle

```
A2A client ──SendMessage──▶ errand-bridge ──SubmitTask──▶ realm (errand/v1)
   ▲                             │  polls TaskStatus             │
   └──── status, artifact ◀──────┘                               │ queue
                                                                  ▼
                              errand-worker ──ClaimTask / AskTask / CompleteTask
                                    │
                                    └─ runs your program (e.g. errand-brief, or Claude Code + gnomcp)
```

A sync skill ends in the transaction that submits it: the realm computes the answer itself and calls `Settle`. An async skill waits in the queue until a registered worker claims it.

| errand state | A2A `TaskState` | who moves it there |
|---|---|---|
| `submitted` | `TASK_STATE_SUBMITTED` | requester (`SubmitTask`) |
| `working` | `TASK_STATE_WORKING` | worker (`ClaimTask`), or requester answering (`AnswerTask`) |
| `input-required` | `TASK_STATE_INPUT_REQUIRED` | worker (`AskTask`) |
| `completed` | `TASK_STATE_COMPLETED` | worker (`CompleteTask`), or the realm for sync skills |
| `failed` | `TASK_STATE_FAILED` | worker (`FailTask`), or the realm for sync skills |
| `rejected` | `TASK_STATE_REJECTED` | worker (`RejectTask`, before claiming) |
| `canceled` | `TASK_STATE_CANCELED` | requester (`CancelTask`) |

Any other transition panics on chain. A task can be claimed by a registered worker and finished by the worker that claimed it, while answers and cancellations come from the requester's address.

## Quick start

Requirements: Go 1.26 (no C toolchain needed), a gnokey key with some testnet GNOT ([faucet](https://faucet.gno.land)).

```sh
go install github.com/zzunkie/errand/cmd/...@latest

# Serve the reader realm as an A2A agent on 127.0.0.1:8090.
errand-bridge -realm gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/reader \
  -key mykey -token-file ~/.errand-token

# Call it.
errand-ask -token-file ~/.errand-token card
errand-ask -token-file ~/.errand-token send \
  '{"skill":"brief","input":{"path":"gno.land/r/gnoland/wugnot","focus":"before-sending-coins"}}'
```

The bridge signs `SubmitTask`, `AnswerTask` and `CancelTask` with your key, which makes your address the requester on chain. Async tasks wait in the realm's queue until a registered worker claims them.

The bridge submits each task with its A2A task id as the `ref`, and it looks up any task it does not hold in memory with `TaskByRef`. A restarted bridge, or a second bridge that signs with the same key, therefore still serves `GetTask`, replies and cancellations for those tasks.

The official Python SDK works the same way ([examples/clients/python_client.py](examples/clients/python_client.py)):

```sh
pip install a2a-sdk
export ERRAND_TOKEN=$(cat ~/.errand-token)
python examples/clients/python_client.py http://127.0.0.1:8090 \
  '{"skill":"brief","input":{"path":"gno.land/r/gnoland/wugnot"}}'
# answer a question from the worker
python examples/clients/python_client.py http://127.0.0.1:8090 'gno.land/r/gnoland/wugnot' --reply-to <task id>
```

### Running a worker

```sh
# The realm owner registers the worker once:
gnokey maketx call -pkgpath gno.land/r/<you>/<realm> -func AddWorker -args <worker address> ...

errand-worker -realm gno.land/r/<you>/<realm> -key worker \
  -exec 'errand-brief -key-file ~/.gemini-key'
```

`errand-worker` claims each queued task, passes the input JSON to the command on stdin, and maps the exit code to a transaction: 0 calls `CompleteTask` with stdout as the result, 3 calls `AskTask` with stdout as the question, and any other code calls `FailTask`. After the requester answers, the command runs again with `ERRAND_QUESTION` and `ERRAND_REPLY` in its environment. If the requester cancels during a run, the worker stops the command, and after a restart the worker reads `HeldIDs` to resume the tasks it held. If a question goes unanswered for longer than `-answer-timeout` (30 minutes by default), the worker calls `FailTask`.

[cmd/errand-brief](cmd/errand-brief/main.go) runs Realm Reader's `brief` skill with the same Go code as the public demo. It checks the path with `vm/qfile` on the Onyx testnet and then mainnet. If the path is on neither network, the Go code asks which package was meant and lists close paths, without calling the model. Otherwise it passes the source files and `Render` output to Gemini ([AI Studio](https://aistudio.google.com/apikey) API key). [examples/workers/brief.sh](examples/workers/brief.sh) runs the same skill locally with Claude Code and gnomcp's chain-reading tools (`gno_read`, `gno_render`, `gno_eval`, `gno_packages`, `gno_account`, `gno_status`).

## Writing an errand realm

A realm creates an `errand.Inbox` from its card and exposes the functions the bridge and the worker call. The input schema is enforced on chain: `Submit` panics on unknown fields, wrong types, values outside an enum or range, and inputs over the size limits, before anything is written.

```go
package translator

import errand "gno.land/p/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/errand/v1"

var inbox = errand.New(errand.Card{
	Name: "Translator", Description: "Translates short texts.", Version: "0.1.0",
	Skills: []errand.Skill{{
		ID: "translate", Name: "Translate a text", Description: "Into the target language.",
		Input: []errand.Field{
			{Name: "text", Type: errand.TypeString, Required: true, MaxLength: 1000},
			{Name: "to", Type: errand.TypeString, Required: true, Enum: []string{"en", "ko", "fr"}},
		},
	}},
})

func SubmitTask(cur realm, skill, input, ref string) string {
	return inbox.Submit(cur.Previous().Address(), skill, input, ref).ID
}
func CancelTask(cur realm, id string) { inbox.Cancel(cur.Previous().Address(), id) }
func AnswerTask(cur realm, id, reply string) { inbox.Answer(cur.Previous().Address(), id, reply) }
func ClaimTask(cur realm, id string) { inbox.Claim(cur.Previous().Address(), id) }
func AskTask(cur realm, id, q string) { inbox.Ask(cur.Previous().Address(), id, q) }
func CompleteTask(cur realm, id, result string) { inbox.Complete(cur.Previous().Address(), id, result) }
func FailTask(cur realm, id, reason string) { inbox.Fail(cur.Previous().Address(), id, reason) }
// plus AddWorker/RemoveWorker guarded by your own admin check,
// the getters TaskStatus, TaskInput, TaskByRef, QueuedTasks, HeldIDs, Exchange, IsWorker,
// CardInfo, SkillInfo, FieldInfo,
// and Render(path string) string, which dispatches to inbox.RenderHome / RenderTask / RenderTasks.
```

[gno/r/reader](gno/r/reader/reader.gno) is a complete async example and [gno/r/lookup](gno/r/lookup/lookup.gno) a sync one.

### Realm interface

| function | caller | purpose |
|---|---|---|
| `SubmitTask(skill, input, ref) string` | requester | submit a task; `ref` is an optional correlation id, unique per requester (the bridge passes the A2A task id) |
| `CancelTask(id)` / `AnswerTask(id, reply)` | requester | withdraw a task / answer a question |
| `ClaimTask(id)` / `AskTask(id, q)` / `CompleteTask(id, r)` / `FailTask(id, why)` / `RejectTask(id, why)` | worker | claim a task, ask a question, finish it, or reject it before claiming |
| `TaskStatus(id)` | anyone | state, A2A state name, note, result, worker, last block, found |
| `TaskInput(id)` | anyone | skill, input JSON, requester, ref, first block, found |
| `TaskByRef(requester, ref)` | anyone | the task a requester submitted with a ref |
| `QueuedTasks(skill, limit)` | anyone | ids waiting for a worker, oldest first |
| `HeldIDs(worker, limit)` / `Exchange(id)` | anyone | tasks a worker holds / the latest question and reply, so a worker can resume |
| `CardInfo()` / `SkillInfo(i)` / `FieldInfo(i, j)` | anyone | the card, read by the bridge to build the A2A agent card |

The functions that change state are crossing functions that take `cur realm` first, as in the template above. The getters are plain functions that return scalar values, so clients read them with `vm/qeval_json` and the realm never builds JSON.

## The agent card

At startup the bridge reads the realm's card and builds the A2A agent card from it. Each skill's input fields are published as JSON Schema in a card extension, [typed skills](docs/typed-skills.md), so a client can build a valid input before it sends anything. When the agent has one skill with a single required string field, plain text works as well: Realm Reader accepts `gno.land/r/gnoland/wugnot` as a message.

Every task and event carries metadata that points back to the chain: `errand.taskId`, `errand.realm`, `errand.page` (the gnoweb page of the task), `errand.tx` and `errand.block`.

## Measured on Onyx

Measured on 2026-12-07 with the commands above; block time was about 3.8 seconds. The client asks for 1.3 times the simulated gas plus 200k and pays 1 ugnot per 1000 gas wanted, the Onyx minimum.

| step | gas used | fee paid |
|---|---|---|
| `SubmitTask`, sync skill answered in the same transaction | 16.7M to 20.2M | 0.022 to 0.027 GNOT |
| `SubmitTask`, async skill | 15.8M to 19.1M | 0.021 to 0.025 GNOT |
| `ClaimTask` | 10.6M to 11.3M | 0.014 to 0.015 GNOT |
| `AskTask` / `AnswerTask` | 10.0M to 10.6M / 9.5M to 10.2M | 0.013 to 0.014 GNOT |
| `CompleteTask` with a 1 KB result | 11.2M to 11.9M | 0.015 to 0.016 GNOT |
| `CancelTask` | 11.2M | 0.015 GNOT |

A sync task returned its result to the A2A client in 1.6 to 3.8 seconds. On the public demo, a `brief` task for an existing path completed 14 to 15 seconds after the client sent it, including 3 to 5 seconds to broadcast `SubmitTask`. When the path did not exist, the question arrived about 10 seconds after sending, and the brief returned 7 to 8 seconds after sending the reply (about 4 seconds after `AnswerTask` was recorded). Invalid inputs (wrong type or unknown skill) fail in under a second without broadcasting a transaction, because the bridge simulates each call first.

## Network, keys and limits

- The bridge listens on 127.0.0.1 by default and requires a bearer token generated at each start. Pass `-public-url`, `-auth none` and `-limit` to run a rate-limited public bridge.
- The bridge signs with the requester key and the worker with the worker key. Each reads its key once from the gnokey keybase.
- The package enforces 4 KB per input, 8 KB per result, 1 KB per question or note, and 10 open async tasks per requester.
- Environment variables for the hosted function (testnet keys and the `POST /work` secret) are listed in [hosted/hosted.go](hosted/hosted.go) and [hosted/worker.go](hosted/worker.go).

## Repository layout

```
gno/p/errand/        the Gno package (tests: gno test ./gno/...)
gno/r/reader/        async example realm
gno/r/lookup/        sync example realm
cmd/errand-bridge/   A2A server for one realm
cmd/errand-worker/   generic worker
cmd/errand-ask/      small A2A client for the terminal
hosted/, api/, web/  public demo: Vercel function and web page (vercel.json)
examples/            worker programs and SDK clients
docs/                the typed-skills card extension
```

## License

Apache-2.0
