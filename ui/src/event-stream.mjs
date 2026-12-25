import { getClientContext } from "./client-context.mjs";

// A browser opens at most six HTTP/1.1 connections to one address, and an
// EventSource keeps one for good. The streams of the desktop window left one
// connection for everything else, so a single slow answer held up every click
// and status read. WebSockets are not counted. This is an EventSource whose
// text arrives over one; the ordinary stream takes over if that is refused,
// as by an older remote host.
export class EventStream extends EventTarget {
  readyState = 0;
  onopen = null;
  onmessage = null;
  onerror = null;
  #types = new Set(["open", "message", "error"]);
  #url;
  #deps;
  #socket = null;
  #source = null;
  #retry = 3000;
  #timer;

  constructor(url, { Socket = globalThis.WebSocket, Source = globalThis.EventSource, base = globalThis.location?.href, schedule = setTimeout, cancel = clearTimeout } = {}) {
    super();
    this.#url = url;
    this.#deps = { Socket, Source, base, schedule, cancel };
    this.#connect();
  }

  addEventListener(type, ...rest) {
    super.addEventListener(type, ...rest);
    if (this.#types.has(type)) return;
    this.#types.add(type);
    if (this.#source) this.#forward(type);
  }

  close() {
    // A browser's own timer functions refuse to be called as methods.
    const { cancel } = this.#deps;
    this.readyState = 2;
    cancel(this.#timer);
    this.#source?.close();
    const socket = this.#socket;
    this.#socket = null;
    socket?.close();
  }

  #emit(type, event = new Event(type)) {
    this["on" + type]?.(event);
    this.dispatchEvent(event);
  }

  #connect() {
    const { Socket, base, schedule } = this.#deps;
    const url = new URL(this.#url, base);
    url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
    const socket = this.#socket = new Socket(url.href);
    let delivered = false, text = "";
    socket.onopen = () => {
      if (socket !== this.#socket) return;
      this.readyState = 1;
      this.#emit("open");
    };
    socket.onmessage = event => {
      if (socket !== this.#socket) return;
      delivered = true;
      const blocks = (text + event.data).split("\n\n");
      text = blocks.pop();
      for (const block of blocks) {
        if (socket !== this.#socket) return;
        this.#read(block);
      }
    };
    socket.onclose = () => {
      if (socket !== this.#socket) return;
      this.#socket = null;
      this.readyState = 0;
      if (!delivered) return this.#fallBack();
      this.#timer = schedule(() => this.#connect(), this.#retry);
      this.#emit("error");
    };
  }

  #read(block) {
    let type = "message";
    const data = [];
    for (const line of block.split("\n")) {
      const colon = line.indexOf(":");
      if (colon < 1) continue; // A comment only keeps the stream alive.
      const value = line.slice(colon + 1).replace(/^ /, "");
      const field = line.slice(0, colon);
      if (field === "event") type = value;
      else if (field === "data") data.push(value);
      else if (field === "retry" && /^\d+$/.test(value)) this.#retry = Number(value);
    }
    if (data.length) this.#emit(type, new MessageEvent(type, { data: data.join("\n") }));
  }

  // It also reports why the stream was refused, and repeats what may recover.
  #fallBack() {
    this.#source = new this.#deps.Source(this.#url);
    for (const type of this.#types) this.#forward(type);
  }

  #forward(type) {
    const source = this.#source;
    source.addEventListener(type, event => {
      this.readyState = source.readyState;
      this.#emit(type, "data" in event ? new MessageEvent(type, { data: event.data }) : new Event(type));
    });
  }
}

// Only the desktop window's own listener is known to offer this, and only
// that window holds this many streams.
export const eventSource = () => getClientContext().desktop_gateway ? EventStream : globalThis.EventSource;
