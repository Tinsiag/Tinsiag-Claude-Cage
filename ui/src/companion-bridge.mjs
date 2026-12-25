// The Windows desktop pet runs in the native shell, which holds no session
// credentials. This page is its bridge to Cage: it forwards the companion
// events to the shell, and performs the shell's requests (send a note to a
// session, pause or take over desktop control, open a session) through the
// same authenticated API the workbench itself uses. The events share a stream
// with the page's notifications: a browser opens at most six connections to
// one host, and a page whose streams take them all waits for every request.

/**
 * @param {object} deps
 * @param {(path: string) => string} deps.runtimeURL
 * @param {(action: string, extra?: object) => Promise<any>} deps.native
 * @param {(path: string, body?: any, method?: string) => Promise<any>} deps.api
 * @param {(terminalId: string) => void} deps.openTerminal
 * @param {(event: MessageEvent) => void} deps.onNotification
 * @param {typeof EventSource} [deps.EventSource]
 * @param {Window} [deps.target]
 * @returns {{ viewed(terminalId: string | null): void, close(): void }}
 */
export function installCompanionBridge({ runtimeURL, native, api, openTerminal, onNotification, EventSource: Source = globalThis.EventSource, target = globalThis.window }) {
  let closed = false;
  let stream = null;
  let retry = null;
  let lastViewed;
  const forward = (operation, extra) => native("companion", { operation, ...extra }).catch(() => {});

  const connect = () => {
    if (closed) return;
    stream = new Source(runtimeURL("/notifications/events?companion=1"));
    stream.addEventListener("notification", onNotification);
    stream.addEventListener("companion", (event) => {
      let detail;
      try {
        detail = JSON.parse(event.data);
      } catch {
        return;
      }
      void forward("event", { event: detail });
    });
    stream.onopen = () => void forward("connection", { connected: true });
    stream.onerror = () => {
      void forward("connection", { connected: false });
      // EventSource retries by itself while it can; start over if it gave up.
      if (stream?.readyState === 2 && !closed && !retry) {
        retry = setTimeout(() => { retry = null; connect(); }, 3000);
      }
    };
  };

  /** Runs one request from the shell and answers it by id. */
  const run = async (command) => {
    switch (command.type) {
      case "send": {
        const started = performance.now();
        const timed = (answer) => ({ ...answer, page_ms: performance.now() - started });
        try {
          const { outcome, detail, timing } = await api("/companion/messages", { session_id: command.session_id, request_id: command.request_id, text: command.text });
          return timed({ outcome, detail, timing });
        } catch (error) {
          // Refused as it is: sending it again would not help. Anything else
          // (Cage restarting, the connection lost) is tried again by the shell;
          // the session drops a repeated request id.
          const refused = [400, 403, 413].includes(error?.status);
          return timed({ outcome: refused ? "failed" : "unavailable", detail: error?.message || "发送失败" });
        }
      }
      case "control":
        return api("/companion/desktop-control", { state: command.state });
      case "hold":
        return api("/companion/desktop-control", { hold: Boolean(command.hold), owner: command.owner, seq: command.seq });
      case "open":
        if (command.terminal_id) openTerminal(command.terminal_id);
        return { ok: true };
      default:
        throw new Error("unknown companion command");
    }
  };

  const onCommand = (event) => {
    const command = event.detail;
    if (!command || typeof command.id !== "string") return;
    void run(command).then(
      (result) => forward("reply", { id: command.id, result }),
      (error) => forward("reply", { id: command.id, error: error?.message || String(error) }),
    );
  };

  target.addEventListener("cage-companion-command", onCommand);
  connect();
  void forward("ready", {});
  return {
    viewed(terminalId) {
      const id = terminalId || null;
      if (id === lastViewed) return;
      lastViewed = id;
      void forward("viewed", { terminal_id: id });
    },
    close() {
      closed = true;
      clearTimeout(retry);
      stream?.close();
      target.removeEventListener("cage-companion-command", onCommand);
      void forward("closed", {});
    },
  };
}
