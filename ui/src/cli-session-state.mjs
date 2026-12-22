import { sameState } from "./workspace-state.mjs";

function inactiveSession(session) {
  return session.active === false && session.running === false
    ? session : { ...session, active: false, running: false };
}

// Keep the server's order, but reuse unchanged rows and the original array so
// a fresh JSON response alone does not trigger a workbench render.
export function reconcileSessionSnapshot(previous, incoming, inactive = false) {
  let changed = previous?.length !== incoming.length;
  const next = incoming.map((session, index) => {
    const value = inactive ? inactiveSession(session) : session;
    const old = previous?.[index];
    if (sameState(old, value)) return old;
    changed = true;
    return value;
  });
  return changed ? next : previous;
}

export function archivedSessionMatchesQuery(session, query) {
  const search = String(query || "").trim().toLocaleLowerCase();
  if (!search) return true;
  return [session.title, session.workspace, session.worktree]
    .filter(Boolean)
    .join(" ")
    .toLocaleLowerCase()
    .includes(search);
}

export function retainArchivedSelection(selected, sessions) {
  if (!selected.size) return selected;
  const ids = new Set(sessions.map(session => session.id));
  const retained = [...selected].filter(id => ids.has(id));
  return retained.length === selected.size ? selected : new Set(retained);
}

// A poll may reorder the list. Only a change to a confirmation target
// invalidates the user's decision, including an unpin in the pinned view.
export function archivedTargetsMatch(pending, sessions, pinnedOnly = false) {
  const byID = new Map(sessions.map(session => [session.id, session]));
  return pending.every(item => {
    const current = byID.get(item.id);
    return current && (!pinnedOnly || current.pinned) &&
      current.workspace === item.workspace && current.worktree === item.worktree &&
      current.title === item.title && Boolean(current.deleting) === Boolean(item.deleting);
  });
}

// The first load (including a user-triggered refresh) shows feedback; routine
// polling is silent. Schedule after completion so requests never overlap.
export function startSessionPolling(request, { onResult, onError, onLoading }, {
  interval = 5000, schedule = setTimeout, cancel = clearTimeout,
} = {}) {
  const controller = new AbortController();
  const { signal } = controller;
  let timer;
  const load = async (foreground = false) => {
    if (signal.aborted) return;
    if (foreground) onLoading?.(true);
    try {
      const result = await request(signal);
      if (!signal.aborted) onResult(result);
    } catch (error) {
      if (!signal.aborted) onError(error);
    } finally {
      if (!signal.aborted && foreground) onLoading?.(false);
    }
    if (!signal.aborted) timer = schedule(() => void load(), interval);
  };
  void load(true);
  return () => { controller.abort(); cancel(timer); };
}
