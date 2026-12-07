"""Call an errand agent with the official A2A Python SDK (a2a-sdk >= 1.0).

    pip install "a2a-sdk[http-server]"
    export ERRAND_TOKEN=...            # the bridge's bearer token, if it uses one

    python python_client.py http://127.0.0.1:8090 \
        '{"skill": "brief", "input": {"path": "gno.land/r/gnoland/wugnot"}}'
    python python_client.py http://127.0.0.1:8090 'the second one' --reply-to <task-id|last>
    python python_client.py http://127.0.0.1:8090 '...' --cancel-after 10

The SDK knows nothing about gno.land. It reads the agent card, sends a
message and streams the task's updates; the bridge turns them into
transactions on the realm and back.
"""

import argparse
import asyncio
import json
import os

import httpx
from a2a.client import ClientConfig, create_client
from a2a.helpers.proto_helpers import new_data_message, new_text_message
from a2a.types import (
    CancelTaskRequest,
    GetTaskRequest,
    Role,
    SendMessageRequest,
    TaskState,
)
from google.protobuf.json_format import MessageToDict


LAST_TASK = os.environ.get('ERRAND_TASK_FILE') or os.path.expanduser('~/.cache/errand/last-task')


def state(s: int) -> str:
    return TaskState.Name(s).removeprefix('TASK_STATE_')


async def main(args: argparse.Namespace) -> None:
    token = os.environ.get('ERRAND_TOKEN', '')
    headers = {'Authorization': f'Bearer {token}'} if token else {}
    async with httpx.AsyncClient(headers=headers, timeout=None) as http:
        client = await create_client(args.agent, client_config=ClientConfig(httpx_client=http))

        if args.reply_to == 'last':
            with open(LAST_TASK) as f:
                args.reply_to = f.read().strip()
        if args.reply_to:
            task = await client.get_task(GetTaskRequest(id=args.reply_to))
            msg = new_text_message(args.message, role=Role.ROLE_USER,
                                   task_id=task.id, context_id=task.context_id)
        else:
            try:
                msg = new_data_message(json.loads(args.message), role=Role.ROLE_USER)
            except json.JSONDecodeError:
                msg = new_text_message(args.message, role=Role.ROLE_USER)

        task_id = args.reply_to
        loop = asyncio.get_running_loop()
        start = loop.time()
        async for event in client.send_message(SendMessageRequest(message=msg)):
            at = f'{loop.time() - start:5.1f}s'
            kind = event.WhichOneof('payload')
            if kind == 'task':
                task_id = event.task.id
                os.makedirs(os.path.dirname(LAST_TASK), exist_ok=True)
                with open(LAST_TASK, 'w') as f:  # so that --reply-to last finds it
                    f.write(task_id)
                meta = MessageToDict(event.task.metadata)
                print(at, 'task', task_id, state(event.task.status.state))
                if 'errand.page' in meta:
                    print(' ' * len(at), 'on chain:', meta['errand.page'])
            elif kind == 'status_update':
                s = event.status_update.status
                text = ' '.join(p.text for p in s.message.parts if p.text)
                print(at, state(s.state), text)
            elif kind == 'artifact_update':
                text = ''.join(p.text for p in event.artifact_update.artifact.parts)
                print(at, 'artifact:', text)
            if args.cancel_after is not None and task_id and loop.time() - start > args.cancel_after:
                task = await client.cancel_task(CancelTaskRequest(id=task_id))
                print(f'{loop.time() - start:5.1f}s', 'cancel ->', state(task.status.state))
                break


if __name__ == '__main__':
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument('agent', help='base URL of the agent')
    p.add_argument('message', help='JSON object (sent as a data part) or text')
    p.add_argument('--reply-to', metavar='TASK_ID', help="answer a task that is waiting for input; 'last' is the last task sent")
    p.add_argument('--cancel-after', type=float, metavar='SECONDS', help='cancel the task after this long')
    asyncio.run(main(p.parse_args()))
