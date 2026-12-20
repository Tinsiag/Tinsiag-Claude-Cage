import { useSyncExternalStore } from "react";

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
