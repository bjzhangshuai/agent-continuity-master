import assert from "node:assert/strict";
import {Client, DeviceRuntime, generateDeviceIdentity, MemoryStore} from "../../sdk/typescript/dist/index.js";

const baseURL = process.env.CONTINUITY_E2E_URL;
const token = process.env.CONTINUITY_E2E_TOKEN;
const accountID = process.env.CONTINUITY_E2E_ACCOUNT_ID;
const taskID = process.env.CONTINUITY_E2E_TASK_ID;
const client = new Client(baseURL, token);
const identity = await generateDeviceIdentity("TypeScript tablet");
const runtime = new DeviceRuntime(client, identity, accountID, new MemoryStore());
await runtime.register();

const first = await runtime.syncOnce();
assert.ok(first.pulled >= 1);
assert.ok((await runtime.receivedEvents()).some(event => event.task_id === taskID && event.payload?.text === "来自 Python 设备的上下文"));

const view = await client.knowledge(taskID);
const current = view.items.find(item => item.branch_id === "main" && item.key === "report.format");
assert.equal(current.status, "confirmed");
assert.equal(current.text, "JSONL");
const sample = JSON.stringify({progress: 70}) + "\n";
assert.equal(JSON.parse(sample.trim()).progress, 70);
const receipt = await runtime.queueKnowledgeReceipt(taskID, [current.event_id], []);
const agent = await client.createAgent({name: "CodeBuddy on tablet", provider: "codebuddy", model: "codebuddy", capabilities: ["capture", "rehydrate"]});
await client.bindTaskAgent(taskID, {agent_id: String(agent.agent_id), resume_mode: "rehydrate", capabilities: ["capture", "rehydrate"]});
const event = await runtime.queueEvent(taskID, "agent.message.created", {text: "TypeScript 设备已接续任务", progress: 70}, {agentID: String(agent.agent_id), providerID: "codebuddy"});
const second = await runtime.syncOnce();
assert.equal(second.pushed, 2);
assert.deepEqual((await client.continuityPackage(taskID)).extensions[view.profile].receipt_event_ids, [receipt.event_id]);
const turnID = process.env.CONTINUITY_E2E_TURN_ID;
if (turnID) {
  const plans = await client.plans();
  assert.equal(plans.status.daily_messages_used, 2);
  assert.equal(plans.status.daily_bot_replies_used, 1);
  assert.equal(plans.status.effective.daily_bot_replies, 500);
  const replay = await client.submitBot(taskID, "expert", "跨设备专家咨询", "sdk-question");
  assert.equal(replay.id, turnID);
  let turn = replay;
  for (let i = 0; i < 40 && turn.status !== "completed"; i++) {
    await new Promise(resolve => setTimeout(resolve, 150));
    turn = await client.botTurn(taskID, turnID);
  }
  assert.equal(turn.status, "completed");
  const pack = await client.continuityPackage(taskID, "codebuddy");
  assert.equal(pack.bot_turns.length, 1);
  assert.equal(pack.bot_turns[0].reply, turn.reply);
  assert.equal((await client.plans()).status.daily_bot_replies_used, 1);
}
console.log(JSON.stringify({bot_verified: Boolean(turnID), task_id: taskID, event_id: event.event_id, device_id: identity.device_id, agent_id: agent.agent_id}));
