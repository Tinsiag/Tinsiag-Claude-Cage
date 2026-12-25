import test from "node:test";
import assert from "node:assert/strict";
import { createRequestQueue, requestLane } from "./request-queue.mjs";

const settle = () => new Promise(resolve => setImmediate(resolve));

test("only reads that wait for the environment are queued", () => {
  assert.equal(requestLane("/environment/versions", "GET"), "long");
  assert.equal(requestLane("/proxy/delay", "POST"), "long");
  assert.equal(requestLane("/token-usage?range=7d", "GET"), "long");
  assert.equal(requestLane("/desktop-instances", "GET"), "read");
  for (const [path, method] of [
    ["/status", "GET"], ["/agent/jobs/one?wait=1", "GET"], ["/terminals", "GET"], ["/client/context", "GET"],
    ["/claude-desktop/vnc-credentials", "GET"], ["/desktop-instances", "POST"], ["/environment/tools", "POST"], ["/safety/check", "POST"],
  ]) assert.equal(requestLane(path, method), "", method + " " + path);
});

test("slow reads leave a connection free and short ones pass long ones", async () => {
  const enter = createRequestQueue({ limit: 2, longLimit: 1 });
  const order = [], release = {};
  const start = (name, lane) => Promise.resolve(enter(lane)).then(done => { order.push(name); release[name] = done; });
  start("versions", "long");
  start("delay", "long");
  start("tabs", "read");
  start("sessions", "read");
  await settle();
  assert.deepEqual(order, ["versions", "tabs"]);
  assert.equal(typeof enter(""), "function", "a click must never wait");
  release.versions();
  await settle();
  assert.deepEqual(order, ["versions", "tabs", "sessions"], "a long read went before a short one");
  release.tabs();
  release.tabs(); // giving a place back twice must not admit two requests
  await settle();
  assert.deepEqual(order, ["versions", "tabs", "sessions", "delay"]);
  start("resources", "read");
  await settle();
  assert.equal(order.length, 4);
  release.sessions();
  await settle();
  assert.equal(order.at(-1), "resources");
});

test("a cancelled read leaves the queue without taking a place", async () => {
  const enter = createRequestQueue({ limit: 1 });
  const first = enter("read");
  const controller = new AbortController();
  const cancelled = enter("read", controller.signal);
  const next = enter("read");
  controller.abort(new Error("closed"));
  await assert.rejects(cancelled, /closed/);
  first();
  const done = await next;
  assert.equal(typeof done, "function");
  await assert.rejects(enter("read", controller.signal), /closed/);
});
