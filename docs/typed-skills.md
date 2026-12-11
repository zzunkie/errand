# Typed skills: an A2A agent card extension

URI: `https://github.com/zzunkie/errand/blob/main/docs/typed-skills.md`

Standard A2A skills describe their input only with media types (`inputModes`) and free-text examples. In an errand realm each skill also declares typed input fields and, optionally, a price in ugnot, and the realm enforces both on chain. This extension publishes the fields as JSON Schema in the agent card, together with each skill's mode and price, so clients and LLMs can build a valid input and know the cost before sending a message.

## Location in the agent card

In `capabilities.extensions` of the agent card:

```json
{
  "uri": "https://github.com/zzunkie/errand/blob/main/docs/typed-skills.md",
  "description": "Each skill takes a JSON object input. Send a data part {\"skill\": <id>, \"input\": {...}}. The realm checks the input on chain against this schema before it stores the task.",
  "params": {
    "realm": "gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/reader/v2",
    "modes": { "brief": "async" },
    "prices": { "brief": "100000ugnot" },
    "schemas": {
      "brief": {
        "type": "object",
        "additionalProperties": false,
        "required": ["path"],
        "properties": {
          "path":  { "type": "string", "maxLength": 200, "description": "package path, e.g. gno.land/r/gnoland/wugnot" },
          "focus": { "type": "string", "maxLength": 256, "enum": ["overview", "how-to-call", "before-sending-coins"] },
          "words": { "type": "integer", "minimum": 50, "maximum": 400 }
        }
      }
    }
  }
}
```

| param | meaning |
|---|---|
| `realm` | the path of the realm that stores the tasks, e.g. `gno.land/r/.../reader/v2` |
| `modes` | per skill: `sync` (answered in the submitting transaction) or `async` (a worker takes it from the queue) |
| `prices` | per priced skill: the coins `SubmitTask` must carry, e.g. `100000ugnot`; skills without an entry are free |
| `schemas` | per skill: a JSON Schema object for the input |

## Field types

| errand type | JSON Schema |
|---|---|
| `string` | `{"type": "string", "maxLength": n}`, plus `enum` when the field lists allowed values. `maxLength` defaults to 256 bytes. |
| `integer` | `{"type": "integer"}`, plus `minimum` and `maximum` when the field has a range |
| `boolean` | `{"type": "boolean"}` |
| `address` | `{"type": "string", "pattern": "^g1[0-9a-z]{38}$"}`; the realm also checks the bech32 checksum |

The realm rejects unknown fields, so every schema has `additionalProperties: false`.

## Sending an input

Send a data part (A2A v1.0 JSON shown) with the skill id and the input object:

```json
{ "data": { "skill": "brief", "input": { "path": "gno.land/r/gnoland/wugnot", "focus": "how-to-call" } } }
```

The bridge also accepts the input fields at the top level of the data part with `skill` beside them, the same JSON in a text part, and `skill` in the message metadata. If the chosen skill (the only skill, or the one named in the metadata) has a single required string field, a plain text message fills that field.

## On-chain checks and simulation

The realm applies the same rules on chain, along with checks that JSON Schema cannot express, such as the bech32 checksum of an address. The bridge simulates `SubmitTask` before broadcasting it. If the realm refuses the input, the A2A task ends in `TASK_STATE_REJECTED` with the realm's message (for example `the realm refused the task: errand: input field words must be between 50 and 400`), and no transaction is broadcast.
