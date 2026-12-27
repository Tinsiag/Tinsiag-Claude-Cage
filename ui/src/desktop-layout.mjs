import { isMultiDesktopMode, reconcileAccountDesktopPanes } from "./account-desktop-state.mjs";
import { adjacentTerminal, reconcileSplits, resizeTerminalSplit, splitTerminal } from "./terminal-splits.mjs";

// A leaf owns exactly one display. Keep the tree while a single pane fills the workspace.
export const emptyLayout = { tree: null, panes: [], focus: "", serial: 0, zoom: false };

export function singleDesktop(account) {
  return { ...emptyLayout, tree: account.id, panes: [account], focus: account.id };
}

function mapLeaves(tree, map) {
  if (typeof tree === "string") return map(tree);
  return { ...tree, first: mapLeaves(tree.first, map), second: mapLeaves(tree.second, map) };
}

// Equal shares along a row/column. A perpendicular branch occupies one
// share. Keep user-adjusted dividers outside the changed run intact.
function balance(tree, previous) {
  const shares = new Map();
  function visit(node, measure) {
    if (typeof node === "string") return { tree: node };
    const first = visit(node.first, measure), second = visit(node.second, measure);
    const a = first.tree.axis === node.axis ? first.count : 1;
    const b = second.tree.axis === node.axis ? second.count : 1;
    const count = a + b;
    if (measure) shares.set(node.id, { a, b });
    const old = shares.get(node.id);
    const sizing = old?.a === a && old.b === b ? node : { ...node, ratio: null, share: a / count };
    return { tree: { ...sizing, first: first.tree, second: second.tree }, count };
  }
  visit(previous, true);
  return visit(tree, false).tree;
}

function reconcile(layout, panes, redirects = {}) {
  if (!panes.length) return emptyLayout;
  if (panes.length === 1) return singleDesktop(panes[0]);
  const remaining = new Set(panes.map(p => p.id));
  const kept = new Map();
  for (const pane of layout.panes) {
    const id = redirects[pane.id] || pane.id;
    if (remaining.delete(id)) kept.set(pane.id, id);
  }
  const keys = new Set(kept.keys());
  const focus = kept.get(layout.focus) || kept.get(adjacentTerminal(layout.tree, layout.focus, keys));
  const [tree] = reconcileSplits([layout.tree], keys);
  return { ...layout, panes, focus, zoom: layout.zoom && panes.length > 1 && kept.has(layout.focus),
    tree: mapLeaves(balance(tree, layout.tree), id => kept.get(id)) };
}

export function hideDesktop(layout, id) {
  return reconcile(layout, layout.panes.filter(p => p.id !== id));
}

export function refreshDesktopLayout(layout, catalog, viewingDefault) {
  const updated = reconcileAccountDesktopPanes(layout.panes, catalog, viewingDefault);
  if (layout.tree) return reconcile(layout, updated, catalog.redirects);
  // The default display can predate discovery of a second account.
  const entry = updated[0] || (viewingDefault && isMultiDesktopMode(catalog) && !catalog.default_removed &&
    catalog.instances?.find(item => item.id === "default"));
  return entry ? singleDesktop(entry) : layout;
}

export function resizeDesktop(layout, id, ratio) {
  return { ...layout, tree: resizeTerminalSplit([layout.tree], id, ratio)[0] };
}

// Preview and commit share this transform. A click switches the current
// display. Only an explicit edge drop or "open beside" creates another pane.
export function placeDesktop(layout, account, drop) {
  const id = account.id;
  if (!layout.tree) return singleDesktop(account);
  const opened = layout.panes.some(p => p.id === id);
  if (opened && !drop) return { ...layout, focus: id };
  const key = drop?.key || layout.focus;
  if (key === id || !layout.panes.some(p => p.id === key)) return layout;
  if (!drop?.side) {
    const tree = mapLeaves(layout.tree, leaf => leaf === key ? id : leaf === id ? key : leaf);
    const panes = opened ? layout.panes : layout.panes.map(p => p.id === key ? account : p);
    return { ...layout, tree, panes, focus: id };
  }
  const base = opened ? hideDesktop(layout, id) : layout;
  const serial = base.serial + 1;
  const [tree] = splitTerminal([base.tree], key, id, drop.side, String(serial));
  return { serial, panes: [...base.panes, account], focus: id, tree: balance(tree, base.tree), zoom: false };
}
