from __future__ import annotations

import json
import os

from agent_continuity import Client, DeviceRuntime, MemoryStore, generate_device_identity

base_url = os.environ["CONTINUITY_E2E_URL"]
token = os.environ["CONTINUITY_E2E_TOKEN"]
account_id = os.environ["CONTINUITY_E2E_ACCOUNT_ID"]

client = Client(base_url, token)
identity = generate_device_identity("Python laptop")
runtime = DeviceRuntime(client, identity, account_id, MemoryStore())
runtime.register()
task = client.create_task("Cross-device SDK E2E", "Python creates; TypeScript continues", origin_device=identity.device_id)
event = runtime.queue_event(task["task_id"], "human.message.created", {"text": "来自 Python 设备的上下文", "progress": 45})
knowledge = runtime.queue_knowledge(task["task_id"], {"key": "report.format", "kind": "constraint", "state": "confirmed",
    "text": "JSONL", "evidence_event_ids": [event["event_id"]], "supersedes_event_ids": []})
report = runtime.sync_once()
assert report["pushed"] == 2
assert client.knowledge(task["task_id"])["items"][0]["event_id"] == knowledge["event_id"]
plans = client.plans()
turn_id = ""
if plans["test_mode"] and plans["bots_enabled"] and plans["catalog"]["version"] == "demo-v2":
    assert plans["status"]["daily_messages_used"] == 1
    account = client.request("POST", "/v1/billing/accounts", {"plan": "free", "currency": "CNY"})
    order = {"billing_account_id": account["billing_account_id"], "version": "demo-v2",
             "plan_id": "bot-expert", "quantity": 1}
    invoice = client.order_plan(order, "sdk-expert-order")["invoice"]["invoice_id"]
    payment = client.create_payment(invoice, "demo", "sdk-expert-payment")["payment"]["payment_id"]
    client.request("POST", f"/v1/billing/invoices/{invoice}/payments/{payment}/simulate", {"outcome": "succeeded"})
    turn_id = client.submit_bot(task["task_id"], "expert", "跨设备专家咨询", "sdk-question")["id"]
print(json.dumps({"turn_id": turn_id, "task_id": task["task_id"], "event_id": event["event_id"], "device_id": identity.device_id}, separators=(",", ":")))
