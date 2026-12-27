import assert from "node:assert/strict";
import test from "node:test";
import { chatProblem, chatQuery, mergeChat, pendingShown, runChatCommand } from "./mobile-cli/desktop-chat-state.mjs";

const epoch = "12345678-1234-4321-aaaa-123456789abc";
const report = (seq, turns, extra = {}) => ({ page: "chat", chat: "c", live: { epoch, seq }, order: ["a"], turns, ...extra });

test("a report changes one turn and keeps the list of chats", () => {
  const chats = [{ id: "c", title: "one" }];
  const first = mergeChat(null, report(1, [{ id: "a", prompt: "q", items: [{ type: "text", text: "1" }] }], { chats }));
  const next = mergeChat(first, report(2, [{ id: "a", prompt: "q", items_from: 1, items: [{ type: "text", text: "2" }] }]));
  assert.deepEqual(next.turns[0].items.map(item => item.text), ["1", "2"]);
  assert.equal(next.chats, chats);
  const other = mergeChat(next, { ...report(1, [{ id: "b", prompt: "x", items: [] }]), order: ["b"], live: { epoch: "other", seq: 1 } });
  assert.deepEqual([other.turns.length, other.chats], [1, chats]);
  assert.equal(mergeChat(next, report(3, [{ id: "a", items_from: 9, items: [] }])), null);
});

test("a phone that lost the connection asks for an answer at once", () => {
  assert.equal(chatQuery(null, 3), "?live=1");
  assert.equal(chatQuery({ epoch, seq: 4 }, 0), "?live=1&after=4&epoch=" + epoch);
  assert.equal(chatQuery({ epoch, seq: 4 }, 1), "?live=now&after=4&epoch=" + epoch);
});

test("a repeated command keeps its identity and names what it saw first", async () => {
  const sent = [], waits = [];
  const command = { id: "1", op: "send", chat: "c", text: "hi" };
  await runChatCommand({ command, epoch, wait: async ms => waits.push(ms), send: async body => {
    sent.push(body);
    if (sent.length < 3) throw Object.assign(new Error("x"), sent.length === 1 ? {} : { status: 503 });
  } });
  assert.deepEqual(sent, [command, { ...command, again: epoch }, { ...command, again: epoch }]);
  assert.deepEqual(waits, [1000, 2000]);
  let tries = 0;
  await assert.rejects(runChatCommand({ command, epoch, wait: async () => {}, send: async () => { tries++; throw Object.assign(new Error("changed"), { status: 409 }); } }), /changed/);
  assert.equal(tries, 1);
  tries = 0;
  await assert.rejects(runChatCommand({ command, epoch, wait: async () => {}, send: async () => { tries++; throw new Error("offline"); } }));
  assert.equal(tries, 6);
});

test("a message on its way is shown once", () => {
  const pending = { text: "**hi** there", after: "a" };
  assert.equal(pendingShown(null, { id: "a" }), false);
  assert.equal(pendingShown(pending, undefined), true);
  assert.equal(pendingShown(pending, { id: "a", prompt: "hi there" }), true);
  assert.equal(pendingShown(pending, { id: "b", prompt: "hi there" }), false);
  assert.equal(pendingShown(pending, { id: "b", prompt: "typed on the computer" }), true);
  assert.equal(pendingShown({ ...pending, sent: true }, { id: "b", prompt: "changed" }), false);
});

test("problems tell whether to ask again", () => {
  const kinds = [[412, 1], [425, 1], [undefined, 1], [503, 5], [503, 6], [409, 1], [403, 1]].map(([status, failures]) => chatProblem({ status, message: "m" }, failures));
  assert.deepEqual(kinds.map(problem => problem.kind), ["closed", "opening", "retry", "retry", "failed", "failed", "failed"]);
  assert.deepEqual(kinds.map(problem => problem.delay === null), [false, false, false, false, true, true, true]);
});
