// The browser opens at most six HTTP/1.1 connections to one address, and the
// native long poll keeps one of them. A few reads that wait for the
// environment could take the rest. Job progress and clicks then waited
// seconds for a request the controller answers in milliseconds.
const reads = new Set([
  "/browser/tabs",
  "/claude-desktop",
  "/cli/sessions",
  "/desktop-instances",
  "/environment/resources",
  "/input/files/desktop/requests",
  "/proxy",
  "/proxy/connections",
]);
// These inspect many programs or files, or time the network.
const longReads = new Set([
  "/app-clones",
  "/environment/cache/inventory",
  "/environment/device-reset",
  "/environment/disk-space",
  "/environment/versions",
  "/host-tools",
  "/proxy/delay",
  "/tailscale",
  "/token-usage",
]);

export function requestLane(path, method) {
  const name = path.split("?", 1)[0];
  // A delay test is a measurement, whichever method starts it.
  if (method !== "GET" && name !== "/proxy/delay") return "";
  return longReads.has(name) ? "long" : reads.has(name) ? "read" : "";
}

// Three reads at a time, of which two may be long, leave two connections free.
export function createRequestQueue({ limit = 3, longLimit = 2 } = {}) {
  let running = 0, long = 0;
  const waiting = [];
  const fits = lane => running < limit && (lane !== "long" || long < longLimit);
  const enter = lane => {
    running++;
    if (lane === "long") long++;
    let left = false;
    return () => {
      if (left) return;
      left = true;
      running--;
      if (lane === "long") long--;
      for (;;) {
        // Short reads go first, so a long one cannot hold them up.
        let index = waiting.findIndex(item => item.lane === "read" && fits("read"));
        if (index < 0) index = waiting.findIndex(item => fits(item.lane));
        if (index < 0) return;
        waiting.splice(index, 1)[0].start();
      }
    };
  };
  // Resolves to the function that gives the place back.
  return (lane, signal) => {
    if (!lane) return () => {};
    if (signal?.aborted) return Promise.reject(signal.reason);
    if (fits(lane)) return enter(lane);
    return new Promise((resolve, reject) => {
      const item = {
        lane,
        start() {
          signal?.removeEventListener("abort", cancel);
          resolve(enter(lane));
        },
      };
      const cancel = () => {
        waiting.splice(waiting.indexOf(item), 1);
        reject(signal.reason);
      };
      signal?.addEventListener("abort", cancel, { once: true });
      waiting.push(item);
    });
  };
}
