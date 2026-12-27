import { useEffect, useState, useSyncExternalStore } from "react";
import { isRemoteClient } from "./client-context.mjs";

export const isWindowVisible = () =>
  document.visibilityState !== "hidden" && window.cageWindowVisible !== false;

export const isWindowFocused = () => {
  if (!isWindowVisible()) return false;
  if (typeof window.cageWindowFocused === "boolean") return window.cageWindowFocused;
  return document.hasFocus();
};

export function subscribeWindowVisibility(notify) {
  document.addEventListener("visibilitychange", notify);
  window.addEventListener("cage-window-visibility", notify);
  return () => {
    document.removeEventListener("visibilitychange", notify);
    window.removeEventListener("cage-window-visibility", notify);
  };
}

function subscribeFocus(notify) {
  const unsubscribe = subscribeWindowVisibility(notify);
  window.addEventListener("cage-window-focus", notify);
  window.addEventListener("focus", notify);
  window.addEventListener("blur", notify);
  return () => {
    unsubscribe();
    window.removeEventListener("cage-window-focus", notify);
    window.removeEventListener("focus", notify);
    window.removeEventListener("blur", notify);
  };
}

export function useWindowVisibility() {
  return useSyncExternalStore(subscribeWindowVisibility, isWindowVisible);
}

export function useWindowFocus() {
  return useSyncExternalStore(subscribeFocus, isWindowFocused);
}

// Keep just the focused local Desktop through a short window occlusion.
// Ordinary browser tabs retain their shorter, in-window switching grace.
export function useDisplayRetention({ desktop, visible, focused, windowVisible, connected, retainWhileHidden = false }) {
  const eligible = connected && (desktop
    ? visible && focused && !isRemoteClient()
    : retainWhileHidden && windowVisible);
  const shown = visible && windowVisible;
  const [warm, setWarm] = useState(false);
  useEffect(() => {
    if (!eligible || shown) { setWarm(eligible); return; }
    const timer = setTimeout(() => setWarm(false), desktop ? 60000 : 2000);
    return () => clearTimeout(timer);
  }, [eligible, shown, desktop]);
  return eligible && warm;
}
