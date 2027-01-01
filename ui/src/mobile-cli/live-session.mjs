// The live view of a conversation. The host answers a long poll with the
// turns that changed, and within a turn only the steps from the first change.

export function mergeLive(current, delta) {
  if (!delta?.live) return delta;
  const same = current?.live && current.live.epoch === delta.live.epoch;
  if (same && delta.live.seq < current.live.seq) return current;
  const known = new Map((same ? current.turns : []).map(turn => [turn.id, turn]));
  for (const { items_from: from = 0, ...turn } of delta.turns || []) {
    const previous = known.get(turn.id)?.items || [];
    // A gap means this phone missed steps: the caller starts over.
    if (from > previous.length) return null;
    known.set(turn.id, { ...turn, items: [...previous.slice(0, from), ...(turn.items || [])] });
  }
  const turns = (delta.order || []).map(id => known.get(id));
  if (turns.some(turn => !turn)) return null;
  const { order: _order, ...session } = delta;
  return { ...session, turns };
}

// An answer to an action still carries the older whole-session form. Only its
// receipt matters here; the live poll brings the content.
export function withAcknowledged(current, reply) {
  const id = reply?.acknowledged_request_id;
  if (!id || current.turns.some(turn => turn.id === id)) return current;
  const turn = reply.turns?.find(entry => entry.id === id);
  return turn ? { ...current, turns: [...current.turns, turn] } : current;
}

// Hosts without the live view send the reply and its tools separately.
export function turnItems(turn) {
  if (turn.items?.length) return turn.items;
  return [
    ...(turn.tools || []).map(tool => ({ type: "tool", ...tool })),
    ...(turn.text ? [{ type: "text", text: turn.text }] : []),
  ];
}

const isStep = item => item.type === "thinking" || item.type === "tool";

// Consecutive reasoning and tool calls read as one stretch of work between
// two pieces of the answer.
export function itemGroups(items) {
  const groups = [];
  items.forEach((item, index) => {
    const last = groups.at(-1);
    if (isStep(item) && last?.kind === "steps") last.items.push(item);
    else groups.push(isStep(item) ? { kind: "steps", key: "s" + index, items: [item] } : { kind: item.type, key: "i" + index, item });
  });
  return groups;
}

export const toolKind = name => {
  if (["Edit", "Write", "MultiEdit", "NotebookEdit"].includes(name)) return "edit";
  if (["Read", "NotebookRead"].includes(name)) return "read";
  if (["Bash", "PowerShell", "BashOutput", "KillShell"].includes(name)) return "command";
  if (["Grep", "Glob", "LS", "ToolSearch"].includes(name)) return "search";
  if (["WebFetch", "WebSearch"].includes(name)) return "web";
  if (["Task", "Agent"].includes(name)) return "agent";
  if (["TodoWrite", "TaskCreate", "TaskUpdate"].includes(name)) return "plan";
  return "other";
};

export function stepCounts(items) {
  const counts = { thinking: 0, edit: 0, read: 0, command: 0, search: 0, web: 0, agent: 0, plan: 0, other: 0, failed: 0, images: 0 };
  for (const item of items) {
    if (item.type === "thinking") counts.thinking++;
    else {
      counts[toolKind(item.name)]++;
      if (item.status === "failed") counts.failed++;
      counts.images += item.images?.length || 0;
    }
  }
  return counts;
}

// One entry per file, in the order the files were first changed.
export function turnChanges(items) {
  const files = new Map();
  for (const item of items) for (const change of item.changes || []) {
    const file = files.get(change.path) || { path: change.path, added: 0, removed: 0, references: [] };
    file.added += change.added || 0;
    file.removed += change.removed || 0;
    if (item.ref && !file.references.includes(item.ref)) file.references.push(item.ref);
    files.set(change.path, file);
  }
  return [...files.values()];
}

// The line a running session shows under its title.
export function currentStep(items) {
  const last = items.at(-1);
  return last && (last.type === "thinking" || last.type === "tool" && last.status === "called") ? last : null;
}
