import test from "node:test";
import assert from "node:assert/strict";
import { EventStream, eventSource } from "./event-stream.mjs";
import { getClientContext, setClientContext } from "./client-context.mjs";

function harness() {
  const sockets = [], sources = [], timers = [];
  class Socket {
    constructor(url) { this.url = url; sockets.push(this); }
    close() { this.closed = true; }
  }
  class Source extends EventTarget {
    readyState = 0;
    constructor(url) { super(); this.url = url; sources.push(this); }
    close() { this.closed = true; }
    emit(type, data) { this.dispatchEvent(data === undefined ? new Event(type) : new MessageEvent(type, { data })); }
  }
  const stream = new EventStream("/api/browser/events?connection=one", {
    Socket, Source, base: "http://localhost:1/",
    // Like a browser's own functions, these refuse to be called as methods.
    schedule(run, delay) { assert.equal(this, undefined); timers.push({ run, delay }); return timers.length; },
    cancel() { assert.equal(this, undefined); timers.length = 0; },
  });
  const seen = [];
  stream.onopen = () => seen.push("open");
  stream.onmessage = event => seen.push("message " + event.data);
  stream.onerror = () => seen.push("error " + stream.readyState);
  stream.addEventListener("request", event => seen.push("request " + event.data));
  return { stream, sockets, sources, timers, seen };
}

test("events arrive over a WebSocket and the stream reconnects", () => {
  const { stream, sockets, sources, timers, seen } = harness();
  assert.equal(sockets[0].url, "ws://localhost:1/api/browser/events?connection=one");
  sockets[0].onopen();
  sockets[0].onmessage({ data: ": connected\n\nretry: 500\n\n" });
  sockets[0].onmessage({ data: "event: request\ndata: {\"id\"" });
  sockets[0].onmessage({ data: ":1}\n\ndata: a\ndata: b\n\n: heartbeat\n\n" });
  assert.deepEqual(seen, ["open", 'request {"id":1}', "message a\nb"]);
  sockets[0].onclose();
  assert.deepEqual(seen.slice(3), ["error 0"]);
  assert.equal(timers[0].delay, 500);
  timers[0].run();
  assert.equal(sockets.length, 2);
  sockets[1].onopen();
  sockets[1].onmessage({ data: "data: again\n\n" });
  sockets[0].onmessage({ data: "data: late\n\n" });
  assert.deepEqual(seen.slice(4), ["open", "message again"]);
  stream.close();
  assert.equal(sockets[1].closed, true);
  sockets[1].onclose();
  assert.equal(stream.readyState, 2);
  assert.equal(seen.length, 6);
  assert.equal(sources.length, 0);
});

test("a refused WebSocket leaves the ordinary stream in place", () => {
  const { stream, sockets, sources, seen } = harness();
  sockets[0].onclose();
  assert.deepEqual(seen, [], "the refusal is no error of the stream");
  assert.equal(sources[0].url, "/api/browser/events?connection=one");
  stream.addEventListener("resolved", event => seen.push("resolved " + event.data));
  sources[0].readyState = 1;
  sources[0].emit("open");
  sources[0].emit("request", "1");
  sources[0].emit("resolved", "2");
  sources[0].readyState = 2;
  sources[0].emit("error");
  assert.deepEqual(seen, ["open", "request 1", "resolved 2", "error 2"]);
  stream.close();
  assert.equal(sources[0].closed, true);
  assert.equal(sockets.length, 1);
});

test("only the desktop window uses it", () => {
  const context = getClientContext();
  setClientContext({ mode: "local", connection_id: "local" });
  assert.equal(eventSource(), globalThis.EventSource);
  setClientContext({ mode: "local", connection_id: "one", desktop_gateway: true });
  assert.equal(eventSource(), EventStream);
  setClientContext(context);
});
