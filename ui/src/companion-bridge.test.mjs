import assert from "node:assert/strict";
import test from "node:test";
import { installCompanionBridge } from "./companion-bridge.mjs";

class FakeSource {
  static last;
  constructor(url) { this.url = url; this.listeners = {}; this.readyState = 1; FakeSource.last = this; }
  addEventListener(name, fn) { this.listeners[name] = fn; }
  close() { this.closed = true; }
}

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

function harness(apiImpl) {
  const sent = [];
  const opened = [];
  const target = new EventTarget();
  const calls = [];
  const notifications = [];
  const bridge = installCompanionBridge({
    runtimeURL: (path) => "/api" + path,
    native: async (action, extra) => { sent.push({ action, ...extra }); return {}; },
    api: async (...args) => { calls.push(args); return apiImpl(...args); },
    openTerminal: (id) => opened.push(id),
    onNotification: (event) => notifications.push(event.data),
    EventSource: FakeSource,
    target,
  });
  const command = (detail) => target.dispatchEvent(Object.assign(new Event("cage-companion-command"), { detail }));
  return { sent, opened, calls, bridge, command, notifications };
}

test("forwards companion events and connection state to the shell", async () => {
  const { sent, notifications } = harness(async () => ({}));
  assert.equal(FakeSource.last.url, "/api/notifications/events?companion=1");
  FakeSource.last.onopen();
  FakeSource.last.listeners.companion({ data: JSON.stringify({ kind: "activity", terminal_id: "t1" }) });
  FakeSource.last.listeners.companion({ data: "not json" });
  FakeSource.last.listeners.notification({ data: "a banner for the page" });
  await settle();
  assert.deepEqual(sent.map((m) => m.operation), ["ready", "connection", "event"]);
  assert.equal(sent[2].event.terminal_id, "t1");
  assert.deepEqual(notifications, ["a banner for the page"]);
});

test("sends a note to the named session and passes on what became of it", async () => {
  const answers = [{ outcome: "held", detail: "d", timing: { total_ms: 5 } }, Object.assign(new Error("gone"), { status: 502 }), Object.assign(new Error("no"), { status: 403 })];
  const { sent, calls, command } = harness(async () => { const next = answers.shift(); if (next instanceof Error) throw next; return next; });
  for (const id of ["c1", "c2", "c3"]) {
    command({ id, type: "send", session_id: "s1", request_id: "r1", text: "hi" });
    await settle(); await settle();
  }
  assert.deepEqual(calls[0], ["/companion/messages", { session_id: "s1", request_id: "r1", text: "hi" }]);
  const replies = sent.filter((m) => m.operation === "reply");
  assert.deepEqual(replies.map((r) => [r.id, r.result.outcome]), [["c1", "held"], ["c2", "unavailable"], ["c3", "failed"]]);
  assert.equal(replies[0].result.timing.total_ms, 5);
  assert.ok(replies.every((r) => r.result.page_ms >= 0));
});

test("desktop control, input hold and opening a session", async () => {
  const { calls, opened, command, bridge, sent } = harness(async (path, body) => ({ path, body }));
  command({ id: "a", type: "control", state: "taken_over" });
  command({ id: "b", type: "hold", hold: true, owner: "pet", seq: 3 });
  command({ id: "c", type: "open", terminal_id: "t9" });
  command({ id: "d", type: "nope" });
  await settle(); await settle();
  assert.deepEqual(calls.map((c) => c[1]), [{ state: "taken_over" }, { hold: true, owner: "pet", seq: 3 }]);
  assert.deepEqual(opened, ["t9"]);
  assert.ok(sent.some((m) => m.operation === "reply" && m.id === "d" && m.error));
  bridge.viewed("t1");
  bridge.viewed("t1");
  bridge.viewed(null);
  await settle();
  assert.deepEqual(sent.filter((m) => m.operation === "viewed").map((m) => m.terminal_id), ["t1", null]);
  bridge.close();
  assert.ok(FakeSource.last.closed);
  // The shell learns that this page answers nothing any more.
  assert.equal(sent.at(-1).operation, "closed");
});
