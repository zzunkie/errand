"""Call an errand agent with the official A2A Python SDK (a2a-sdk >= 1.0).

    pip install "a2a-sdk[http-server]"
    ERRAND_TOKEN=... python python_client.py http://127.0.0.1:8092 \
        '{"skill": "brief", "input": {"path": "gno.land/r/gnoland/wugnot"}}'

The SDK knows nothing about gno.land. It reads the agent card, sends a
message and streams the task's updates; the bridge turns them into
transactions on the realm and back.
"""

import asyncio
import json
import os
import sys

import httpx
from a2a.client import ClientConfig, create_client
from a2a.helpers.proto_helpers import new_data_message, new_text_message
from a2a.types import CancelTaskRequest, Role, SendMessageRequest, TaskState
from google.protobuf.json_format import MessageToDict


async def main(url: str, payload: str, cancel_after: float | None) -> None:
    token = os.environ.get('ERRAND_TOKEN', '')
    headers = {'Authorization': f'Bearer {token}'} if token else {}
    async with httpx.AsyncClient(headers=headers, timeout=None) as http:
        client = await create_client(url, client_config=ClientConfig(httpx_client=http))
        try:
            msg = new_data_message(json.loads(payload), role=Role.ROLE_USER)
        except json.JSONDecodeError:
            msg = new_text_message(payload, role=Role.ROLE_USER)

        task_id = None
        loop = asyncio.get_running_loop()
        start = loop.time()
        async for event in client.send_message(SendMessageRequest(message=msg)):
            at = f'{loop.time() - start:5.1f}s'
            kind = event.WhichOneof('payload')
            if kind == 'task':
                task_id = event.task.id
                meta = MessageToDict(event.task.metadata)
                print(at, 'task', task_id, TaskState.Name(event.task.status.state), meta.get('errand.page', ''))
            elif kind == 'status_update':
                s = event.status_update.status
                text = ' '.join(p.text for p in s.message.parts if p.text)
                print(at, TaskState.Name(s.state), text)
            elif kind == 'artifact_update':
                text = ''.join(p.text for p in event.artifact_update.artifact.parts)
                print(at, 'artifact:', text)
            if cancel_after is not None and task_id and loop.time() - start > cancel_after:
                task = await client.cancel_task(CancelTaskRequest(id=task_id))
                print(f'{loop.time() - start:5.1f}s', 'cancel ->', TaskState.Name(task.status.state))
                break


if __name__ == '__main__':
    if len(sys.argv) < 3:
        sys.exit('usage: python_client.py <agent-url> <json-or-text> [cancel-after-seconds]')
    asyncio.run(main(sys.argv[1], sys.argv[2], float(sys.argv[3]) if len(sys.argv) > 3 else None))
