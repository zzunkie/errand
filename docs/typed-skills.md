# Typed skills: an A2A agent card extension

URI: `https://github.com/zzunkie/errand/blob/main/docs/typed-skills.md`

A2A skills describe their input with media types (`inputModes`) and free-text examples. An errand realm knows more than that: each skill declares typed input fields, and the realm checks every submitted input against them on chain. This extension publishes those fields in the agent card as JSON Schema, so a client or an LLM can build a valid input before it sends a message.

## Where it appears

In `capabilities.extensions` of the agent card:

```json
{
  "uri": "https://github.com/zzunkie/errand/blob/main/docs/typed-skills.md",
  "description": "Each skill takes a JSON object input. ...",
  "params": {
    "realm": "gno.land/r/g13qmfvtf64l6qr36k3jda7g27pzqerlf7sdx0m2/realmreader",
    "modes": { "brief": "async" },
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
| `realm` | the gno.land package path that stores the tasks |
| `modes` | per skill: `sync` (answered in the submitting transaction) or `async` (a worker takes it from the queue) |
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

The bridge also accepts the input fields at the top level of the data part with `skill` beside them, the same JSON in a text part, and `skill` in the message metadata. When the agent has one skill and it has a single required string field, a plain text message fills that field.

## What the schema does not cover

The schema in the card is a convenience for clients. The realm's checks are what count: the bridge simulates `SubmitTask` before broadcasting it, and if the realm refuses the input, the A2A task ends in `TASK_STATE_REJECTED` with the realm's message, for example `errand: input field words must be between 50 and 400`. Nothing is stored on chain in that case.
