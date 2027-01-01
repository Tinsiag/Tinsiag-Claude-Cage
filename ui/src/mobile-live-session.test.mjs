import test from "node:test";
import assert from "node:assert/strict";
import { itemGroups, mergeLive, stepCounts, turnChanges, turnItems, withAcknowledged } from "./mobile-cli/live-session.mjs";

const text = value => ({ type: "text", text: value });
const tool = (id, extra) => ({ type: "tool", id, name: "Read", status: "completed", ...extra });
const full = { id: "s", live: { epoch: "e", seq: 4 }, order: ["a", "b"], turns: [
  { id: "a", prompt: "1", status: "completed", items: [text("one")] },
  { id: "b", prompt: "2", status: "running", items: [text("two"), tool("t", { status: "called" })] },
] };

test("a live answer replaces only the changed steps", () => {
  const first = mergeLive(null, full);
  const next = mergeLive(first, { id: "s", live: { epoch: "e", seq: 5 }, order: ["a", "b"], turns: [
    { id: "b", prompt: "2", status: "completed", items_from: 1, items: [tool("t"), text("done")] }] });
  assert.equal(next.turns[0], first.turns[0], "an unchanged turn must keep its identity");
  assert.deepEqual(next.turns[1].items, [text("two"), tool("t"), text("done")]);
  assert.equal(next.turns[1].status, "completed");
  assert.equal(next.order, undefined);
  assert.equal(first.turns[1].items[1].status, "called", "the previous view must not change");
});

test("a late, incomplete or restarted live answer cannot damage the view", () => {
  const first = mergeLive(null, full);
  assert.equal(mergeLive(first, { live: { epoch: "e", seq: 3 }, order: [], turns: [] }), first);
  assert.equal(mergeLive(first, { live: { epoch: "e", seq: 5 }, order: ["a", "c"], turns: [] }), null);
  assert.equal(mergeLive(first, { live: { epoch: "e", seq: 5 }, order: ["a"], turns: [{ id: "a", items_from: 3, items: [] }] }), null);
  const restarted = mergeLive(first, { live: { epoch: "f", seq: 1 }, order: ["a"], turns: [{ id: "a", items: [text("new")] }] });
  assert.deepEqual(restarted.turns.map(turn => turn.items), [[text("new")]]);
  assert.equal(mergeLive(first, { live: { epoch: "f", seq: 1 }, order: ["a"], turns: [] }), null);
});

test("an accepted message appears once before the live answer arrives", () => {
  const first = mergeLive(null, full);
  const reply = { acknowledged_request_id: "c", turns: [{ id: "a" }, { id: "c", prompt: "3", status: "queued" }] };
  const shown = withAcknowledged(first, reply);
  assert.deepEqual(shown.turns.map(turn => turn.id), ["a", "b", "c"]);
  assert.equal(withAcknowledged(shown, reply), shown);
});

test("steps are grouped between answers and older hosts still render", () => {
  const items = [{ type: "thinking", text: "x" }, tool("1", { images: ["p", "q"] }), text("a"), tool("2", { name: "Bash", status: "failed" }), { type: "user", text: "wait" }];
  assert.deepEqual(itemGroups(items).map(group => group.kind), ["steps", "text", "steps", "user"]);
  const counts = stepCounts(items.filter(item => item.type !== "text" && item.type !== "user"));
  assert.deepEqual([counts.thinking, counts.read, counts.command, counts.failed, counts.images], [1, 1, 1, 1, 2]);
  assert.deepEqual(turnItems({ text: "hi", tools: [{ id: "1", name: "Read" }] }), [{ type: "tool", id: "1", name: "Read" }, text("hi")]);
});

test("changes are summed per file with every edit's reference", () => {
  const edit = (ref, path, added, removed) => tool(ref, { name: "Edit", ref, changes: [{ path, added, removed }] });
  assert.deepEqual(turnChanges([edit("1", "a.js", 2, 1), edit("2", "b.js", 1, 0), edit("3", "a.js", 1, 1)]), [
    { path: "a.js", added: 3, removed: 2, references: ["1", "3"] }, { path: "b.js", added: 1, removed: 0, references: ["2"] }]);
});
