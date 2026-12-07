# Errand

Errand lets a gno.land realm serve as an [A2A](https://a2a-protocol.org) agent. Tasks, their inputs, the questions a worker asks, and the results are stored in the realm. Any A2A client can call the realm through a small bridge, and any wallet can call it from its gnoweb page.

It has three parts:

| part | what it does |
|---|---|
| `p/.../errand/v1` (Gno package) | Task store with the A2A task lifecycle, typed skill inputs checked on chain, per-requester limits, events, and gnoweb pages. A realm wraps it in about 60 lines plus its card. |
| `errand-bridge` (Go) | Serves one errand realm as an A2A v1.0 agent with [a2a-go](https://github.com/a2aproject/a2a-go). It turns each A2A message into a `SubmitTask` transaction and reports every state change the realm records as A2A events. |
| `errand-worker` (Go) | Takes queued tasks from a realm and runs any program on them: a shell script, or an LLM agent that reads the chain through [gnomcp](https://github.com/gnoverse/gno-mcp). |

## Live on the Onyx testnet

| realm | skills | page |
|---|---|---|
| `r/g13q...x0m2/reader` | `brief` (async): an AI worker reads a package from the chain and writes a brief | [reader](https://onyx.testnets.gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/reader) |
| `r/g13q...x0m2/lookup` | `resolve-user`, `balance` (sync): answered by the realm in the submitting transaction | [lookup](https://onyx.testnets.gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/lookup) |
| `p/g13q...x0m2/errand/v1` | the package both realms use | [source](https://onyx.testnets.gno.land/p/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/errand/v1$source) |

[Task 1 of reader](https://onyx.testnets.gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/reader:task/1) shows the full round trip. The worker could not find the requested path and asked which package was meant. The bridge was restarted while the task waited, and the A2A client sent its answer to the new bridge process, which found the task in the realm. The worker then completed it. Each step is a transaction you can follow in the task's history.

## How a task moves

```
A2A client ──message/send──▶ errand-bridge ──SubmitTask──▶ realm (p/errand)
   ▲                             │  polls TaskStatus             │
   └──── status, artifact ◀──────┘                               │ queue
                                                                  ▼
                              errand-worker ──ClaimTask / AskTask / CompleteTask
                                    │
                                    └─ runs your program (e.g. Claude Code + gnomcp)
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

The realm refuses any other transition. Only registered workers can claim, only the worker holding a task can finish it, and only the requester can answer or cancel.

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

The bridge signs `SubmitTask`, `AnswerTask` and `CancelTask` with your key, so your address is the requester of the tasks it files. A task waits in the queue until a worker takes it.

The bridge files each task with its A2A task id as the ref, and it reads any task it does not hold in memory back from the realm with `TaskByRef`. A restarted bridge, or a second bridge using the same key, still answers `GetTask`, replies and cancellations for those tasks.

The official Python SDK works the same way ([examples/clients/python_client.py](examples/clients/python_client.py)):

```sh
pip install "a2a-sdk[http-server]"
export ERRAND_TOKEN=$(cat ~/.errand-token)
python examples/clients/python_client.py http://127.0.0.1:8090 \
  '{"skill":"brief","input":{"path":"gno.land/r/gnoland/wugnot"}}'
# answer a question from the worker
python examples/clients/python_client.py http://127.0.0.1:8090 'gno.land/r/gnoland/wugnot' --reply-to <task id>
```

### Run a worker

```sh
# The realm owner registers the worker once:
gnokey maketx call -pkgpath gno.land/r/<you>/<realm> -func AddWorker -args <worker address> ...

errand-worker -realm gno.land/r/<you>/<realm> -key worker -exec ./examples/workers/brief.sh
```

`errand-worker` claims each queued task, passes the input JSON to the program on stdin, and reports the result according to the program's exit code: 0 completes the task with stdout as the result, 3 asks the requester the question printed on stdout, and any other code fails the task. When the requester answers, the program runs again with `ERRAND_QUESTION` and `ERRAND_REPLY` set. If the requester cancels while the program runs, the worker stops it. A restarted worker reads `HeldIDs` and picks up the tasks it held.

[examples/workers/brief.sh](examples/workers/brief.sh) is the worker behind the reader realm. It runs Claude Code with gnomcp's read-only tools (`gno_read`, `gno_render`, `gno_eval`, `gno_packages`, ...) and no shell or file access.

## Write your own errand realm

Define a card, create an inbox, and expose the functions the bridge and the worker call. The input schema is enforced on chain: `Submit` panics on unknown fields, wrong types, values outside the enum or range, and inputs over the size limits, so nothing invalid is stored.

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
// and Render: inbox.RenderHome / RenderTask / RenderTasks.
```

[gno/r/reader](gno/r/reader/reader.gno) is a complete async example and [gno/r/lookup](gno/r/lookup/lookup.gno) a sync one.

### Realm interface

| function | caller | purpose |
|---|---|---|
| `SubmitTask(skill, input, ref) string` | requester | file a task; `ref` is an optional correlation id, unique per requester (the bridge passes the A2A task id) |
| `CancelTask(id)` / `AnswerTask(id, reply)` | requester | withdraw a task / answer a question |
| `ClaimTask(id)` / `AskTask(id, q)` / `CompleteTask(id, r)` / `FailTask(id, why)` / `RejectTask(id, why)` | worker | work a task |
| `TaskStatus(id)` | anyone | state, A2A state name, note, result, worker, last block, found |
| `TaskInput(id)` | anyone | skill, input JSON, requester, ref, first block, found |
| `TaskByRef(requester, ref)` | anyone | the task a requester filed with a ref |
| `QueuedTasks(skill, limit)` | anyone | ids waiting for a worker, oldest first |
| `HeldIDs(worker, limit)` / `Exchange(id)` | anyone | tasks a worker holds / the latest question and reply, so a worker can resume |
| `CardInfo()` / `SkillInfo(i)` / `FieldInfo(i, j)` | anyone | the card, read by the bridge to build the A2A agent card |

The getters return plain values so that clients can read them with `vm/qeval_json` and no JSON is built in the realm.

## The agent card

The bridge builds the A2A agent card from the realm's card when it starts. Each skill's input schema goes into a card extension, [typed skills](docs/typed-skills.md), as JSON Schema, so a client can build a valid input before sending. When the agent has one skill and that skill has a single required string field, plain text works too: the reader agent accepts `gno.land/r/gnoland/wugnot` as a message.

Every task and event carries metadata that points back to the chain: `errand.taskId`, `errand.realm`, `errand.page` (the gnoweb page of the task), `errand.tx` and `errand.block`.

## Measured on Onyx

Measured on 2026-12-07 with the commands above; block time was about 3.8 seconds. The client asks for 1.3 times the simulated gas plus 200k and pays 1 ugnot per 1000 gas wanted, the Onyx minimum.

| step | gas used | fee paid |
|---|---|---|
| `SubmitTask`, sync skill answered in the same tx | 17.5M | 0.023 GNOT |
| `SubmitTask`, async skill | 15.8M | 0.021 GNOT |
| `ClaimTask` | 10.6M to 10.9M | 0.014 GNOT |
| `AskTask` / `AnswerTask` | 10.0M / 9.5M | 0.013 GNOT each |
| `CompleteTask` with a 1 KB result | 11.2M | 0.015 GNOT |

A sync task returned its result to the A2A client 2.8 to 3.8 seconds after the message was sent. An async `brief` task took 25 seconds end to end, of which the worker program ran 13 seconds. A rejected input (wrong type, unknown skill) comes back in under a second, because the bridge simulates each call before broadcasting it.

## Security model

- The bridge listens on 127.0.0.1 by default and requires a bearer token generated at each start. `-public-url` and `-auth none` exist for demos and should sit behind your own proxy.
- The bridge holds the requester key and the worker holds the worker key. The keys are read once from the gnokey keybase into memory.
- Limits are enforced by the package: 4 KB input, 8 KB result, 1 KB notes, 10 open async tasks per requester.
- Chain content is untrusted. The example worker gives the LLM only gnomcp's read-only tools, and the prompt treats everything it reads as data.

## Repository layout

```
gno/p/errand/        the Gno package (tests: gno test ./gno/...)
gno/r/reader/        async example realm
gno/r/lookup/        sync example realm
cmd/errand-bridge/   A2A server for one realm
cmd/errand-worker/   generic worker
cmd/errand-ask/      small A2A client for the terminal
examples/            worker programs and SDK clients
docs/                the typed-skills card extension
```

## License

Apache-2.0
