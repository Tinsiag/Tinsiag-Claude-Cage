// The app's WebView has no DOM storage: there, choices last until the app is
// closed. A browser keeps them.
const memory = new Map();

function storage() {
  try { return globalThis.localStorage || null; } catch { return null; }
}

export function preference(key) {
  if (memory.has(key)) return memory.get(key);
  try { return storage()?.getItem(key) ?? null; } catch { return null; }
}

export function setPreference(key, value) {
  memory.set(key, value);
  try { storage()?.setItem(key, value); } catch { /* Kept in memory. */ }
}
