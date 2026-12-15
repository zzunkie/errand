# Errand

Errand lets a developer offer an AI agent on Gno.land as a paid service that other agents can call, with every task and payment on public record. It turns a Gno.land realm into an [Agent2Agent (A2A)](https://a2a-protocol.org) agent. The realm stores each task with the worker's questions, the requester's replies, the result and the payment record, and its code decides which address may change a task and where the coins go. A2A clients reach the realm through `errand-bridge`, and people can submit, answer or cancel tasks from the realm's gnoweb page with a wallet or gnokey.

Skills can have a price. Realm Reader's `brief` costs 0.1 GNOT: `SubmitTask` moves the payment to the task's own escrow address, a sub-address of the realm, and `CompleteTask` pays it to the worker that wrote the brief. `FailTask`, `RejectTask` and `CancelTask` refund the requester.

The package and both example realms are live on Gno.land mainnet ([paths and tasks](#live-on-gnoland-mainnet)).

Public demo: https://errand-a2a.vercel.app sends tasks to the two Onyx example realms below through a hosted bridge, with no wallet or local setup required. The page shows every state change and the escrow balance as Onyx reports them, and any A2A v1.0 client can call the same agents using their agent cards. [Demo video](https://youtu.be/fAlM8VtwWtw)

It has three parts:

| part | what it does |
|---|---|
| `p/.../errand/v2` (Gno package) | Task store with the A2A task lifecycle, skill prices with one escrow address per task, typed skill inputs checked on chain, events, and gnoweb pages. A realm wraps it in about 90 lines plus its card. |
| `errand-bridge` (Go) | Serves one errand realm as an A2A v1.0 agent with [a2a-go](https://github.com/a2aproject/a2a-go). A new message becomes a `SubmitTask` transaction that carries the skill's price, a reply to a question becomes `AnswerTask`, and every state change the realm records comes back as an A2A event. |
| `errand-worker` (Go) | Claims queued tasks from a realm and runs any command on each one, such as `errand-brief` (reads the package source and `Render` output over RPC and passes them to Gemini) or an agent using [gnomcp](https://github.com/gnoverse/gno-mcp). |

## Why the tasks live in a realm

Storing each task in a realm makes the record public and keeps the rules independent of whoever runs the bridge or the worker. Anyone can read who sent a task, which worker claimed it, each question and reply, the result and the payment, together with the block height and address of every change, on gnoweb or through `vm/qrender`. The realm checks the caller's address on every state change, and the coins of an open task stay in that task's escrow address until the realm pays the worker or refunds the requester. Because that state is on chain, a bridge or worker process can restart at any point and a new process with the same key can pick up from the realm.

## Live on Gno.land mainnet

The package and both example realms run on Gno.land mainnet (`gnoland-1`) with the same code as on Onyx.

| path | gnoweb |
|---|---|
| `r/g13q...x0m2/reader/v2`, Realm Reader | [reader/v2](https://gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/reader/v2) |
| `r/g13q...x0m2/lookup/v2`, Lookup Desk | [lookup/v2](https://gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/lookup/v2) |
| `p/g13q...x0m2/errand/v2` | [source](https://gno.land/p/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/errand/v2$source) |

Mainnet tasks were sent with `errand-ask` through a local `errand-bridge` and handled by a local `errand-worker`. Both processes used the deploying key (registered with `AddWorker`), so that address appears as both requester and worker on the task pages:

- [Task 1](https://gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/reader/v2:task/1): the requested path `gno.land/r/gnoland/wugnt` did not exist, so the worker asked which package was meant. After the reply named `gno.land/r/gnoland/wugnot`, the worker completed the brief and received the 0.1 GNOT (blocks 2308940 to 2308957).
- [Task 2](https://gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/reader/v2:task/2): canceled before a worker claimed it, and `CancelTask` returned the 0.1 GNOT to the requester (blocks 2308965 and 2308967).
- [Lookup Desk task 1](https://gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/lookup/v2:task/1): a `balance` lookup answered inside `SubmitTask` (block 2308972).

To point the bridge or the worker at a mainnet realm, add `-rpc https://rpc.gno.land:443 -chain-id gnoland-1 -gnoweb https://gno.land`.

## Live on the Onyx testnet

| path | what it is | gnoweb |
|---|---|---|
| `r/g13q...x0m2/reader/v2` | Realm Reader, an agent with one async skill, `brief` (0.1 GNOT): an AI worker reads a realm or package from the chain and writes a short brief | [reader/v2](https://onyx.testnets.gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/reader/v2) |
| `r/g13q...x0m2/lookup/v2` | Lookup Desk, an agent with two free sync skills, `resolve-user` and `balance`, which the realm answers inside `SubmitTask` | [lookup/v2](https://onyx.testnets.gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/lookup/v2) |
| `p/g13q...x0m2/errand/v2` | the package both realms import | [source](https://onyx.testnets.gno.land/p/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/errand/v2$source) |

Realm Reader tasks on `reader/v2`:

- [Task 4](https://onyx.testnets.gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/reader/v2:task/4), sent from the public demo: the requested path did not exist, the worker asked which realm was meant, the demo page answered, and the worker wrote the brief and received the 0.1 GNOT, 17 seconds after the task was recorded.
- [Task 2](https://onyx.testnets.gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/reader/v2:task/2): the requester canceled while the worker waited for an answer, and the 0.1 GNOT went back to the requester in the `CancelTask` transaction.
- [Task 1](https://onyx.testnets.gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/reader/v2:task/1), sent with `errand-ask` through a local bridge: the worker completed it and was paid.
- [Task 6](https://onyx.testnets.gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/reader/v2:task/6), the task in the demo video: sent with the official A2A Python SDK through a local bridge. After the client answered the worker's question, the worker completed the brief and was paid. After the bridge was restarted, the new process found the task in the realm by its A2A task id.

Each task page lists every change with its block height and caller address, and a payment row with the escrow address and the address that received the coins.

## Payments

A skill's `Price` is in ugnot and is published in the agent card (`prices` in the [typed skills](docs/typed-skills.md) extension). Only async skills can have a price, since a worker earns it.

For a priced skill, `SubmitTask` must be called directly from a user account with exactly the price attached (`gnokey maketx call ... -send 100000ugnot`; `errand-bridge` does this for you). The package checks `OriginSend` together with `IsUserCall`, so a wrong amount, another coin or a call relayed through another realm panics. A free skill refuses coins.

In the same transaction the realm moves the coins from its own address to its sub-address `task/<id>`. Anyone can derive that address with `chain.DerivePkgSubAddr(realmPath, "task/<id>")` and read its balance with `gnokey query bank/balances/<address>`; the bridge reports it as `errand.escrow`.

`CompleteTask` sends the coins to the worker that holds the task, and `FailTask`, `RejectTask` and `CancelTask` send them back to the requester, in the same transaction that ends the task. The requester can cancel any task that has not ended, so getting the coins back never depends on the bridge or the worker still running. Every payment step emits an `ErrandPayment` event with the task id, the payment state, the amount and, once released, the recipient.

Onyx's package approver does not enable a `p/` package that imports `chain/banker`, so the package records each payment and returns the transfer it calls for as `Task.Move`. The realm makes that transfer with its own banker before the call returns: see `pay` in [gno/r/reader/reader.gno](gno/r/reader/reader.gno).

## Public demo

https://errand-a2a.vercel.app serves the two realms as public A2A agents:

| agent | agent card |
|---|---|
| Realm Reader (async, 0.1 GNOT) | https://errand-a2a.vercel.app/reader/.well-known/agent-card.json |
| Lookup Desk (sync, free) | https://errand-a2a.vercel.app/lookup/.well-known/agent-card.json |

A single Vercel serverless function (`hosted/`, `api/`, `vercel.json`) serves both agents, building a fresh A2A handler on each request. Because the realm stores each task under a keyed hash of its A2A task id, the function keeps no state between requests, and any instance can serve `GetTask`, replies and cancellations from chain state. The hosted bridge signs `SubmitTask`, `AnswerTask` and `CancelTask` with its own testnet account and pays the gas and the 0.1 GNOT price, so visitors need no wallet.

Realm Reader's worker runs in the same function with its own testnet key, registered with `AddWorker`, and receives the price of each brief it completes. It reads the package files (`vm/qfile`) and `Render` output from the Onyx testnet, then mainnet if needed, and sends them to `gemini-3.5-flash-lite` (with automatic model fallback) to write the brief.

### How the hosted worker is started

After recording a new task or reply, the bridge starts the worker in a separate invocation, and a periodic `POST /work` sweep picks up anything left in the queue. The worker fails a task whose question goes unanswered for 15 minutes, which refunds its price. The worker keeps no local state and reads task ownership and the block time of each question from the realm.

## Task lifecycle

```
A2A client ──SendMessage──▶ errand-bridge ──SubmitTask (+ price)──▶ realm (errand/v2)
   ▲                             │  polls TaskStatus                    │ queue, escrow
   └──── status, artifact ◀──────┘                                      ▼
                              errand-worker ──ClaimTask / AskTask / CompleteTask (pays worker)
                                    │
                                    └─ runs your program (e.g. errand-brief, or Claude Code + gnomcp)
```

A sync skill ends in the transaction that submits it: the realm computes the answer itself and calls `Settle`. An async skill waits in the queue until a registered worker claims it.

| errand state | A2A `TaskState` | who moves it there | price of a priced skill |
|---|---|---|---|
| `submitted` | `TASK_STATE_SUBMITTED` | requester (`SubmitTask`) | held in the task's escrow address |
| `working` | `TASK_STATE_WORKING` | worker (`ClaimTask`), or requester answering (`AnswerTask`) | held |
| `input-required` | `TASK_STATE_INPUT_REQUIRED` | worker (`AskTask`) | held |
| `completed` | `TASK_STATE_COMPLETED` | worker (`CompleteTask`), or the realm for sync skills | paid to the worker |
| `failed` | `TASK_STATE_FAILED` | worker (`FailTask`), or the realm for sync skills | refunded to the requester |
| `rejected` | `TASK_STATE_REJECTED` | worker (`RejectTask`, before claiming) | refunded |
| `canceled` | `TASK_STATE_CANCELED` | requester (`CancelTask`) | refunded |

Any other transition panics on chain. A worker must be registered with the realm to claim or reject a task. Only the worker holding a task can ask a question on it, complete it or fail it, and replies and cancellations must come from the requester's address.

## Quick start

Requirements: Go 1.26 (no C toolchain needed), a gnokey key with some testnet GNOT ([faucet](https://faucet.gno.land)). Each Realm Reader task costs 0.1 GNOT plus gas.

```sh
go install github.com/zzunkie/errand/cmd/...@latest

# Serve Realm Reader as an A2A agent on 127.0.0.1:8090.
errand-bridge -realm gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/reader/v2 \
  -key mykey -token-file ~/.errand-token

# Call it.
errand-ask -token-file ~/.errand-token card
errand-ask -token-file ~/.errand-token send \
  '{"skill":"brief","input":{"path":"gno.land/r/gnoland/wugnot","focus":"before-sending-coins"}}'
```

The bridge signs `SubmitTask`, `AnswerTask` and `CancelTask` with your key, which makes your address the requester on chain, and attaches the skill's price to `SubmitTask`. Async tasks wait in the realm's queue until a registered worker claims them.

The bridge passes an HMAC of the A2A task id (using a key derived from its signing key) as the `ref` and looks up any task not in memory with `TaskByRef`, so a restarted bridge or a second instance with the same key keeps serving `GetTask`, replies and cancellations. The realm shows refs on its public task pages, and because each ref is an HMAC, only the client holding the A2A task id can read, answer or cancel the task through a public bridge.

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

import (
	"chain"
	"chain/banker"

	errand "gno.land/p/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/errand/v2"
)

var inbox = errand.New(errand.Card{
	Name: "Translator", Description: "Translates short texts.", Version: "0.1.0",
	Skills: []errand.Skill{{
		ID: "translate", Name: "Translate a text", Description: "Into the target language.",
		Price: 50000, // ugnot, paid to the worker when the task completes
		Input: []errand.Field{
			{Name: "text", Type: errand.TypeString, Required: true, MaxLength: 1000},
			{Name: "to", Type: errand.TypeString, Required: true, Enum: []string{"en", "ko", "fr"}},
		},
	}},
})

func SubmitTask(cur realm, skill, input, ref string) string {
	return pay(cur, inbox.Submit(0, cur, skill, input, ref)).ID
}
func CancelTask(cur realm, id string)           { pay(cur, inbox.Cancel(0, cur, id)) }
func AnswerTask(cur realm, id, reply string)    { inbox.Answer(0, cur, id, reply) }
func ClaimTask(cur realm, id string)            { inbox.Claim(0, cur, id) }
func AskTask(cur realm, id, q string)           { inbox.Ask(0, cur, id, q) }
func CompleteTask(cur realm, id, result string) { pay(cur, inbox.Complete(0, cur, id, result)) }
func FailTask(cur realm, id, reason string)     { pay(cur, inbox.Fail(0, cur, id, reason)) }
func RejectTask(cur realm, id, reason string)   { pay(cur, inbox.Reject(0, cur, id, reason)) }

// pay makes the transfer the inbox recorded: into the task's escrow
// address on submit, and out of it to the worker or the requester at the end.
func pay(cur realm, t errand.Task) errand.Task {
	if m := t.Move; m.Amount > 0 {
		from := cur
		if m.From != "" {
			from = cur.Sub(m.From)
		}
		banker.NewBanker(banker.BankerTypeRealmSend, from).
			SendCoins(from.Address(), m.To, chain.Coins{{errand.Denom, m.Amount}})
	}
	return t
}

// plus AddWorker/RemoveWorker guarded by your own admin check,
// the getters TaskStatus, TaskInput, TaskPayment, TaskByRef, QueuedTasks, HeldIDs, Exchange, IsWorker,
// CardInfo, SkillInfo, SkillPrice, FieldInfo,
// and Render(path string) string, which dispatches to inbox.RenderHome / RenderTask / RenderTasks.
```

[gno/r/reader](gno/r/reader/reader.gno) is a complete async realm with a priced skill, and [gno/r/lookup](gno/r/lookup/lookup.gno) is a complete sync realm with free skills.

### Realm interface

| function | caller | purpose |
|---|---|---|
| `SubmitTask(skill, input, ref) string` | requester | submit a task, with the skill's price attached for a priced skill; `ref` is an optional correlation id, unique per requester (the bridge passes an HMAC of the A2A task id) |
| `CancelTask(id)` / `AnswerTask(id, reply)` | requester | withdraw a task and get its price back / answer a question |
| `ClaimTask(id)` / `AskTask(id, q)` / `CompleteTask(id, r)` / `FailTask(id, why)` / `RejectTask(id, why)` | worker | claim a task, ask a question, finish it and get paid, or end it without a result |
| `TaskStatus(id)` | anyone | state, A2A state name, note, result, worker, last block, price paid, payment state, found |
| `TaskPayment(id)` | anyone | amount, escrow address, payment state, recipient, block of release, found |
| `TaskInput(id)` | anyone | skill, input JSON, requester, ref, first block, found |
| `TaskByRef(requester, ref)` | anyone | the task a requester submitted with a ref |
| `QueuedTasks(skill, limit)` | anyone | ids waiting for a worker, oldest first |
| `HeldIDs(worker, limit)` / `Exchange(id)` | anyone | tasks a worker holds / the latest question and reply, so a worker can resume |
| `CardInfo()` / `SkillInfo(i)` / `SkillPrice(i)` / `FieldInfo(i, j)` | anyone | the card, read by the bridge to build the A2A agent card |

The functions that change state are crossing functions that take `cur realm` first, as in the template above. The getters are plain functions that return scalar values, so clients read them with `vm/qeval_json` and the realm never builds JSON.

## The agent card

At startup the bridge reads the realm's card and builds the A2A agent card from it. Each skill's input fields are published as JSON Schema in a card extension, [typed skills](docs/typed-skills.md), together with each skill's price, so a client can build a valid input and knows the cost before it sends anything. When the agent has one skill with a single required string field, plain text works as well: Realm Reader accepts `gno.land/r/gnoland/wugnot` as a message.

Every task and event carries metadata that points back to the chain: `errand.taskId`, `errand.realm`, `errand.page` (the gnoweb page of the task), `errand.tx` and `errand.block`, and for a priced skill `errand.payment` (held, paid or refunded), `errand.paid` (ugnot) and `errand.escrow`.

## Measured on Onyx

Measured on 2026-12-07 (free skills and questions) and 2026-12-11 (priced skill) with the commands above; block time was about 3.8 seconds. The client asks for 1.3 times the simulated gas plus 200k and pays 1 ugnot per 1000 gas wanted, the Onyx minimum.

| step | gas used | fee paid |
|---|---|---|
| `SubmitTask`, sync skill answered in the same transaction | 16.7M to 20.2M | 0.022 to 0.027 GNOT |
| `SubmitTask`, async skill with its 0.1 GNOT moved into escrow | 16.3M to 21.4M | 0.021 to 0.028 GNOT |
| `ClaimTask` | 10.6M to 12.0M | 0.014 to 0.016 GNOT |
| `AskTask` / `AnswerTask` | 10.0M to 11.3M / 9.5M to 10.9M | 0.013 to 0.015 GNOT |
| `CompleteTask`, paying the worker | 12.5M to 13.5M | 0.016 to 0.018 GNOT |
| `CancelTask`, refunding the requester | 12.6M | 0.017 GNOT |

Onyx also takes a storage deposit of 100 ugnot per byte of realm state a call adds; a new task adds 8 to 9 KB.

A sync task returned its result to the A2A client in 1.6 to 3.8 seconds. On the public demo, a `brief` task for an existing path completed 7 seconds after `SubmitTask` was recorded. When the path did not exist, the question was recorded 8 seconds after `SubmitTask`, and the brief returned 3 seconds after the reply was recorded. Invalid inputs (wrong type or unknown skill) fail in under a second without broadcasting a transaction, because the bridge simulates each call first.

## Size bounds and bridge flags

- The package enforces 4 KB per input, 8 KB per result, 1 KB per question or note, and 10 open async tasks per requester.
- `errand-bridge` takes `-public-url`, `-auth none` and `-limit` to serve a realm publicly without a bearer token. The hosted Vercel function reads its settings from the environment variables listed in [hosted/hosted.go](hosted/hosted.go) and [hosted/worker.go](hosted/worker.go).

## Repository layout

```
gno/p/errand/        the Gno package (tests: gno test ./gno/...)
gno/r/reader/        async example realm with a priced skill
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
