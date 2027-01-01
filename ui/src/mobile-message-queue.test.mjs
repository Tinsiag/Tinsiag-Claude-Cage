import test from "node:test";
import assert from "node:assert/strict";
import {
  activeTurnIdForQueue,
  canDrainQueue,
  inDesktop,
  canEditDraft,
  canSendImmediately,
  dequeueMessage,
  desktopEchoed,
  desktopReceipt,
  enqueueMessage,
  reconcileDesktopReceipts,
  reconcileDispatchError,
  reconcileQueueWithSnapshot,
  removeQueuedMessage,
  requeueAtFront,
  shouldPauseQueueAfterTurn,
  shouldRetryOnQueueAction,
} from "./mobile-cli/message-queue.mjs";

const idleState = () => ({
  visible: true,
  ready: true,
  session: { can_send: true, single_turn: false },
  running: false,
  busy: false,
  confirming: false,
  uncertain: false,
  readProgress: "",
  readError: "",
  waitingSync: false,
  queueLength: 0,
  queuePaused: false,
});

test("canSendImmediately requires an idle, synced, unpaused empty queue", () => {
  assert.equal(canSendImmediately(idleState()), true);
  assert.equal(canSendImmediately({ ...idleState(), running: true }), false);
  assert.equal(canSendImmediately({ ...idleState(), busy: true }), false);
  assert.equal(canSendImmediately({ ...idleState(), uncertain: true }), false);
  assert.equal(canSendImmediately({ ...idleState(), waitingSync: true }), false);
  assert.equal(canSendImmediately({ ...idleState(), queueLength: 1 }), false);
  assert.equal(canSendImmediately({ ...idleState(), queuePaused: true }), false);
});

test("canDrainQueue drains FIFO only when visible, ready, idle, and unpaused", () => {
  const readyToDrain = { ...idleState(), queueLength: 2 };
  assert.equal(canDrainQueue(readyToDrain), true);
  assert.equal(canDrainQueue({ ...readyToDrain, session: { paused: true } }), false);
  assert.equal(canDrainQueue({ ...readyToDrain, visible: false }), false);
  assert.equal(canDrainQueue({ ...readyToDrain, ready: false }), false);
  assert.equal(canDrainQueue({ ...readyToDrain, running: true }), false);
  assert.equal(canDrainQueue({ ...readyToDrain, queuePaused: true }), false);
  assert.equal(canDrainQueue({ ...readyToDrain, waitingSync: true }), false);
  assert.equal(canDrainQueue({ ...readyToDrain, session: { can_send: false } }), false);
  assert.equal(canDrainQueue({ ...readyToDrain, session: { single_turn: true } }), false);
});

test("canEditDraft keeps the draft editable while a terminal session connects, not when unavailable", () => {
  const connecting = { can_send: false, terminal_available: true, paused: false, single_turn: false };
  assert.equal(canEditDraft({ ready: true, session: { can_send: true } }), true);
  assert.equal(canEditDraft({ ready: true, session: connecting }), true);
  // Sending stays gated while connecting.
  assert.equal(canDrainQueue({ ...idleState(), queueLength: 1, session: connecting }), false);
  assert.equal(canEditDraft({ ready: true, session: { ...connecting, terminal_available: false } }), false);
  assert.equal(canEditDraft({ ready: true, session: { ...connecting, paused: true } }), false);
  assert.equal(canEditDraft({ ready: true, session: { ...connecting, single_turn: true } }), false);
  assert.equal(canEditDraft({ ready: true, session: null }), false);
  assert.equal(canEditDraft({ ready: false, session: connecting }), false);
});

test("shouldRetryOnQueueAction triggers reconnect only when polling or recovery has stopped and queue is not paused", () => {
  assert.equal(shouldRetryOnQueueAction({
    readError: "",
    connectionError: "",
    uncertain: false,
    confirming: false,
  }), false);

  assert.equal(shouldRetryOnQueueAction({
    readError: "已自动重连5次，仍未恢复。",
    connectionError: "",
    uncertain: false,
    confirming: false,
  }), true);

  assert.equal(shouldRetryOnQueueAction({
    readError: "",
    connectionError: "会话连接暂未就绪，请重试。",
    uncertain: false,
    confirming: false,
  }), true);

  assert.equal(shouldRetryOnQueueAction({
    readError: "",
    connectionError: "",
    uncertain: true,
    confirming: false,
  }), true);

  // Do not abort an already-running pending-message recovery attempt, even if
  // /open or read errors are also present.
  assert.equal(shouldRetryOnQueueAction({
    readError: "",
    connectionError: "",
    uncertain: true,
    confirming: true,
  }), false);

  assert.equal(shouldRetryOnQueueAction({
    readError: "",
    connectionError: "会话连接暂未就绪，请重试。",
    uncertain: true,
    confirming: true,
  }), false);

  assert.equal(shouldRetryOnQueueAction({
    readError: "已自动重连5次，仍未恢复。",
    connectionError: "",
    uncertain: true,
    confirming: true,
  }), false);

  // Respect paused queue when queueing another message; resumeQueue passes queuePaused: false.
  assert.equal(shouldRetryOnQueueAction({
    readError: "已自动重连5次，仍未恢复。",
    connectionError: "",
    uncertain: false,
    confirming: false,
    queuePaused: true,
  }), false);
});

test("queue operations preserve FIFO ordering and avoid duplicate request IDs", () => {
  const m1 = { request_id: "r1", text: "first" };
  const m2 = { request_id: "r2", text: "second" };
  let q = [];
  q = enqueueMessage(q, m1);
  q = enqueueMessage(q, m2);
  q = enqueueMessage(q, m1);
  assert.deepEqual(q, [m1, m2]);

  const { head, rest } = dequeueMessage(q);
  assert.deepEqual(head, m1);
  assert.deepEqual(rest, [m2]);

  const requeued = requeueAtFront(rest, m1);
  assert.deepEqual(requeued, [m1, m2]);

  const afterRemove = removeQueuedMessage(requeued, "r1");
  assert.deepEqual(afterRemove, [m2]);
});

test("shouldPauseQueueAfterTurn pauses queued messages when an active turn stops or fails", () => {
  assert.equal(shouldPauseQueueAfterTurn({ id: "t1", status: "running" }, { id: "t1", status: "completed" }, 1), false);
  assert.equal(shouldPauseQueueAfterTurn({ id: "t1", status: "running" }, { id: "t1", status: "stopped" }, 1), true);
  assert.equal(shouldPauseQueueAfterTurn({ id: "t1", status: "running" }, { id: "t1", status: "failed" }, 1), true);
  assert.equal(shouldPauseQueueAfterTurn({ id: "t1", status: "stopping" }, { id: "t1", status: "interrupted" }, 2), true);
  assert.equal(shouldPauseQueueAfterTurn({ id: "t1", status: "stopped" }, { id: "t1", status: "stopped" }, 1), false);
  assert.equal(shouldPauseQueueAfterTurn({ id: "t1", status: "running" }, { id: "t1", status: "stopped" }, 0), false);
});

test("reconcileDispatchError re-queues on first 409 and waits for sync, pausing on repeated 409", () => {
  const m1 = { request_id: "r1", text: "first" };
  const m2 = { request_id: "r2", text: "second" };

  const first = reconcileDispatchError({
    error: Object.assign(new Error("busy"), { status: 409 }),
    item: m1,
    draft: "",
    queue: [m2],
    previousConflictId: null,
  });
  assert.deepEqual(first.queue, [m1, m2]);
  assert.equal(first.waitingSync, true);
  assert.equal(first.paused, false);
  assert.equal(first.conflictId, "r1");
  assert.equal(first.reload, true);

  const repeated = reconcileDispatchError({
    error: Object.assign(new Error("busy"), { status: 409 }),
    item: m1,
    draft: "",
    queue: [m2],
    previousConflictId: "r1",
  });
  assert.deepEqual(repeated.queue, [m1, m2]);
  assert.equal(repeated.waitingSync, false);
  assert.equal(repeated.paused, true);
  assert.equal(repeated.actionError, "busy");
});

test("reconcileDispatchError preserves order and never drops messages on 4xx errors", () => {
  const m1 = { request_id: "r1", text: "first" };
  const m2 = { request_id: "r2", text: "second" };

  const withRemainingQueue = reconcileDispatchError({
    error: Object.assign(new Error("invalid"), { status: 400 }),
    item: m1,
    draft: "",
    queue: [m2],
    previousConflictId: null,
  });
  assert.deepEqual(withRemainingQueue.queue, [m1, m2]);
  assert.equal(withRemainingQueue.paused, true);
  assert.equal(withRemainingQueue.draft, "");
  assert.equal(withRemainingQueue.actionError, "invalid");

  const withDraftOnly = reconcileDispatchError({
    error: Object.assign(new Error("invalid"), { status: 400 }),
    item: m1,
    draft: "typing next",
    queue: [],
    previousConflictId: null,
  });
  assert.deepEqual(withDraftOnly.queue, [m1]);
  assert.equal(withDraftOnly.paused, true);
  assert.equal(withDraftOnly.draft, "typing next");

  const standalone = reconcileDispatchError({
    error: Object.assign(new Error("invalid"), { status: 400 }),
    item: m1,
    draft: "",
    queue: [],
    previousConflictId: null,
  });
  assert.deepEqual(standalone.queue, []);
  assert.equal(standalone.paused, false);
  assert.equal(standalone.draft, "first");
});

test("reconcileDispatchError marks network and 5xx failures as uncertain without dropping queue", () => {
  const m1 = { request_id: "r1", text: "first" };
  const m2 = { request_id: "r2", text: "second" };
  const netErr = reconcileDispatchError({
    error: new Error("offline"),
    item: m1,
    draft: "draft",
    queue: [m2],
    previousConflictId: null,
  });
  assert.equal(netErr.keepPending, true);
  assert.equal(netErr.uncertain, true);
  assert.deepEqual(netErr.queue, [m2]);
  assert.equal(netErr.draft, "draft");
  assert.equal(netErr.reload, true);
});

test("activeTurnIdForQueue prefers the active turn and falls back to pending submission", () => {
  assert.equal(activeTurnIdForQueue({ turns: [{ id: "t1", status: "running" }] }, { request_id: "r1" }), "t1");
  assert.equal(activeTurnIdForQueue({ turns: [{ id: "t1", status: "completed" }] }, { request_id: "r1" }), "r1");
  assert.equal(activeTurnIdForQueue({ turns: [{ id: "t1", status: "completed" }] }, null), null);
});

test("reconcileQueueWithSnapshot pauses queued messages after switching back to an abnormally ended turn", () => {
  for (const status of ["failed", "stopped", "interrupted"]) {
    const result = reconcileQueueWithSnapshot({
      prevTurn: null,
      snapshot: { turns: [{ id: "t1", status }] },
      queueLength: 1,
      paused: false,
      waitingTurnId: "t1",
      pendingRequestId: null,
    });
    assert.deepEqual(result, { paused: true, waitingTurnId: null });
  }

  const failedBeforeLaterTurn = reconcileQueueWithSnapshot({
    prevTurn: null,
    snapshot: { turns: [{ id: "t1", status: "failed" }, { id: "t2", status: "completed" }] },
    queueLength: 1,
    paused: false,
    waitingTurnId: "t1",
    pendingRequestId: null,
  });
  assert.deepEqual(failedBeforeLaterTurn, { paused: true, waitingTurnId: null });

  const truncatedAbnormal = reconcileQueueWithSnapshot({
    prevTurn: null,
    snapshot: { turns: [{ id: "t9", status: "interrupted" }] },
    queueLength: 1,
    paused: false,
    waitingTurnId: "t1",
    pendingRequestId: null,
  });
  assert.deepEqual(truncatedAbnormal, { paused: true, waitingTurnId: null });
});

test("reconcileQueueWithSnapshot resumes cleanly after completed turn and tracks active turns", () => {
  const completed = reconcileQueueWithSnapshot({
    prevTurn: null,
    snapshot: { turns: [{ id: "t1", status: "completed" }] },
    queueLength: 2,
    paused: false,
    waitingTurnId: "t1",
    pendingRequestId: null,
  });
  assert.deepEqual(completed, { paused: false, waitingTurnId: null });

  const stillRunning = reconcileQueueWithSnapshot({
    prevTurn: null,
    snapshot: { turns: [{ id: "t1", status: "running" }] },
    queueLength: 1,
    paused: false,
    waitingTurnId: "t1",
    pendingRequestId: null,
  });
  assert.deepEqual(stillRunning, { paused: false, waitingTurnId: "t1" });

  const completedThenDesktopRunning = reconcileQueueWithSnapshot({
    prevTurn: null,
    snapshot: { turns: [{ id: "t1", status: "completed" }, { id: "t2", status: "running" }] },
    queueLength: 1,
    paused: false,
    waitingTurnId: "t1",
    pendingRequestId: null,
  });
  assert.deepEqual(completedThenDesktopRunning, { paused: false, waitingTurnId: "t2" });

  const pendingNotYetAdmitted = reconcileQueueWithSnapshot({
    prevTurn: null,
    snapshot: { turns: [{ id: "t0", status: "completed" }] },
    queueLength: 1,
    paused: false,
    waitingTurnId: "r1",
    pendingRequestId: "r1",
  });
  assert.deepEqual(pendingNotYetAdmitted, { paused: false, waitingTurnId: "r1" });

  const discoveredRunningAfterConflict = reconcileQueueWithSnapshot({
    prevTurn: null,
    snapshot: { turns: [{ id: "t2", status: "running" }] },
    queueLength: 1,
    paused: false,
    waitingTurnId: null,
    pendingRequestId: null,
  });
  assert.deepEqual(discoveredRunningAfterConflict, { paused: false, waitingTurnId: "t2" });
});

test("a session of Claude Desktop takes messages through its window", () => {
  assert.equal(inDesktop({ claude_desktop: true, can_send: false }), true);
  assert.equal(inDesktop({ origin: "desktop", running: false, can_send: false }), true);
  assert.equal(inDesktop({ origin: "desktop", running: true, can_send: false }), false, "a terminal runs it now");
  assert.equal(inDesktop({ origin: "desktop", running: true, can_send: true }), false);
  assert.equal(inDesktop({ origin: "", can_send: false }), false);
  assert.equal(inDesktop(null), false);
  const state = { visible: true, ready: true, session: { can_send: false }, running: false, busy: false, confirming: false, uncertain: false, readProgress: "", readError: "", waitingSync: false, queueLength: 1, queuePaused: false };
  assert.equal(canDrainQueue(state), false);
  assert.equal(canDrainQueue({ ...state, desktop: true }), true);
  assert.equal(canDrainQueue({ ...state, desktop: true, running: true }), false);
});

test("a message Claude Desktop refused stays first, gets a new number and waits for the user", () => {
  const item = { request_id: "old", text: "hello", desktop: true, note: true, now: true }, other = { request_id: "next", text: "later" };
  const refused = reconcileDispatchError({ error: { status: 422, message: "有未发送的内容" }, item, draft: "typing", queue: [other], id: () => "new" });
  assert.deepEqual(refused.queue, [{ request_id: "new", text: "hello" }, other]);
  assert.deepEqual([refused.paused, refused.waitingSync, refused.uncertain, refused.keepPending, refused.refused, refused.actionError, refused.draft], [true, false, false, false, true, "有未发送的内容", "typing"]);
  // The session left Desktop meanwhile: read it again and go on.
  const gone = reconcileDispatchError({ error: { status: 409, message: "x" }, item, draft: "", queue: [], id: () => "new" });
  assert.deepEqual([gone.queue[0].request_id, gone.paused, gone.waitingSync, gone.refused, gone.actionError], ["new", false, true, false, ""]);
  const again = reconcileDispatchError({ error: { status: 409, message: "x" }, item, draft: "", queue: [], desktopLost: true, id: () => "new" });
  assert.deepEqual([again.paused, again.waitingSync, again.refused, again.actionError], [true, false, true, "x"]);
  // Without an answer it may have gone out: the same number asks once more.
  const lost = reconcileDispatchError({ error: { status: 503 }, item, draft: "", queue: [] });
  assert.deepEqual([lost.keepPending, lost.uncertain, lost.queue], [true, true, []]);
});

test("Desktop supplements wait for the POST but not the end of the turn", () => {
  const later = { request_id: "later" }, first = { request_id: "one", note: true }, second = { request_id: "two", note: true };
  const queue = enqueueMessage(enqueueMessage([later], first, true), second, true);
  assert.deepEqual(queue, [first, second, later]);
  assert.deepEqual(enqueueMessage([later], first), [later, first]);
  const state = { ...idleState(), desktop: true, session: { can_send: false }, running: true, queueLength: queue.length, note: true };
  assert.equal(canDrainQueue(state), true);
  for (const blocked of [{ note: false }, { busy: true }, { confirming: true }, { uncertain: true }, { queuePaused: true },
    { waitingSync: true }, { readError: "offline" }, { desktop: false, session: { can_send: true } }]) {
    assert.equal(canDrainQueue({ ...state, ...blocked }), false);
  }
});

test("only held Desktop acknowledgements bridge the gap until each transcript echo", () => {
  const echo = { type: "user", text: "again", waiting: true };
  const turn = { id: "run", status: "running", items: [{ ...echo, waiting: false }] };
  const first = desktopReceipt({ request_id: "one", text: "again" }, turn, []);
  const pending = reconcileDesktopReceipts([first], turn, null, true);
  assert.equal(pending[0].delivered, undefined, "no receipt during recovery");
  assert.deepEqual(reconcileDesktopReceipts(pending, turn, "one", false), []);
  const received = reconcileDesktopReceipts(pending, turn, "one", true);
  assert.equal(received[0].delivered, true);
  const second = desktopReceipt({ request_id: "two", text: "again" }, turn, received);
  const both = reconcileDesktopReceipts([...received, second], turn, "two", true);
  assert.equal(both.length, 2);
  const next = { ...turn, items: [...turn.items, echo] };
  assert.equal(desktopEchoed(first, next), true);
  assert.deepEqual(reconcileDesktopReceipts(pending, next, "one", true), [], "live echo before HTTP");
  const remaining = reconcileDesktopReceipts(both, next);
  assert.deepEqual(remaining.map(entry => entry.request_id), ["two"]);
  assert.deepEqual(reconcileDesktopReceipts(remaining, { ...next, items: [...next.items, echo] }), []);
  assert.deepEqual(reconcileDesktopReceipts(remaining, { ...turn, status: "completed" }), []);
  assert.deepEqual(reconcileDesktopReceipts(remaining, { ...turn, id: "other" }), []);
  const photo = desktopReceipt({ request_id: "photo", text: 'photo\n\n<attached_image path="/x/cli-attachments/one/file.png" />' }, turn, []);
  assert.equal(desktopEchoed(photo, { ...turn, items: [{ ...echo, text: "" }] }), true);
  assert.equal(desktopEchoed(photo, { ...turn, items: [{ type: "user", text: "photo", images: ["img"] }] }), true);
  const another = desktopReceipt({ request_id: "another", text: photo.text.replace("photo", "another") }, turn, [photo]);
  assert.equal(desktopEchoed(another, { ...turn, items: [{ ...echo, text: "" }] }), false);
  assert.equal(desktopEchoed(another, { ...turn, items: [{ type: "user", text: "photo", images: ["img"] }, { ...echo, text: "" }] }), true);
});

test("a turn interrupted by a message sent at once does not hold up the queue", () => {
  const prevTurn = { id: "a", status: "running" }, snapshot = { turns: [{ id: "a", status: "stopped" }] };
  assert.equal(reconcileQueueWithSnapshot({ prevTurn, snapshot, queueLength: 1, paused: false, waitingTurnId: "a" }).paused, true);
  assert.equal(reconcileQueueWithSnapshot({ prevTurn, snapshot, queueLength: 1, paused: false, waitingTurnId: "a", hurried: "a" }).paused, false);
  assert.equal(reconcileQueueWithSnapshot({ prevTurn, snapshot, queueLength: 1, paused: false, waitingTurnId: null, hurried: "a" }).paused, false);
});
