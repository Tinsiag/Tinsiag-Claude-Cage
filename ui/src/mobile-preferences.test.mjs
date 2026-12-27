import assert from "node:assert/strict";
import test from "node:test";
import { preference, setPreference } from "./mobile-cli/preferences.mjs";

test("choices survive a WebView without DOM storage", t => {
  const define = value => Object.defineProperty(globalThis, "localStorage", { configurable: true, ...value });
  const original = Object.getOwnPropertyDescriptor(globalThis, "localStorage");
  t.after(() => original ? Object.defineProperty(globalThis, "localStorage", original) : delete globalThis.localStorage);
  define({ value: null });
  assert.equal(preference("a"), null);
  setPreference("a", "1");
  assert.equal(preference("a"), "1");
  define({ get() { throw new Error("denied"); } });
  assert.equal(preference("b"), null);
  setPreference("b", "2");
  assert.equal(preference("b"), "2");
  const kept = new Map([["c", "3"]]);
  define({ value: { getItem: key => kept.get(key) ?? null, setItem: (key, value) => kept.set(key, value) } });
  assert.equal(preference("c"), "3");
  setPreference("c", "4");
  assert.equal(kept.get("c"), "4");
});
