import test from "node:test";
import assert from "node:assert/strict";
import { hideDesktop, emptyLayout, placeDesktop, refreshDesktopLayout,
  resizeDesktop, singleDesktop } from "./desktop-layout.mjs";
import { terminalGeometry } from "./terminal-splits.mjs";

const [a, b, c, d] = ["default", "b", "c", "d"].map(id => ({ id, account_id: id, running: true }));
const split = (layout, tab, target, side) => placeDesktop(layout, tab, { key: target.id, side });
const positions = layout => {
  const { panes } = terminalGeometry(layout.tree, 1200, 900);
  return Object.fromEntries(layout.panes.map(p => [p.id, panes.get(p.id)]));
};

test("a third Desktop shares the row or column, and moving it to another edge collapses its old slot", () => {
  const pair = split(singleDesktop(a), b, a, "right");
  const three = split(pair, c, b, "left");
  const columns = positions(three);
  assert.ok(columns.default.left < columns.c.left && columns.c.left < columns.b.left);
  assert.ok(Object.values(columns).every(p => Math.abs(p.width - (1200 - 16) / 3) < 1));
  const mixed = split(three, c, b, "top");
  const boxes = positions(mixed);
  assert.deepEqual(boxes.default, positions(pair).default);
  assert.equal(boxes.b.left, boxes.c.left);
  assert.ok(boxes.c.top < boxes.b.top);
  const grid = split(mixed, d, a, "bottom");
  assert.equal(positions(grid).d.top, boxes.b.top);
  assert.equal(hideDesktop(grid, d.id).focus, a.id);
  assert.deepEqual(positions(hideDesktop(grid, d.id)), boxes);
});

test("center swaps two displays without disturbing custom dividers, or replaces a pane from the sidebar", () => {
  const pair = split(singleDesktop(a), b, a, "right");
  const grid = split(resizeDesktop(pair, pair.tree.id, .38), c, b, "bottom");
  const before = positions(grid);
  const moved = placeDesktop(grid, a, { key: c.id });
  assert.deepEqual(positions(moved), { default: before.c, b: before.b, c: before.default });
  const replaced = placeDesktop(moved, d, { key: b.id });
  assert.deepEqual(positions(replaced), { default: before.c, d: before.b, c: before.default });
  assert.equal(hideDesktop(singleDesktop(a), a.id), emptyLayout);
});

test("catalog changes merge redirected accounts without leaving empty panes", () => {
  const catalog = { supported: true, instances: [a, b, c] };
  const first = refreshDesktopLayout(emptyLayout, catalog, true);
  assert.equal(first.focus, a.id);
  assert.equal(refreshDesktopLayout(emptyLayout, catalog, false), emptyLayout);
  const layout = split(split(first, b, a, "right"), c, b, "bottom");
  const refreshed = refreshDesktopLayout(layout, {
    instances: [{ ...b, label: "renamed" }, c], redirects: { default: "b" },
  }, true);
  assert.deepEqual(refreshed.panes.map(p => p.id), ["b", "c"]);
  assert.equal(refreshed.panes[0].label, "renamed");
  const merged = refreshDesktopLayout(refreshed, { instances: [b], redirects: { c: "b" } }, true);
  assert.equal(merged.focus, b.id);
  assert.equal(merged.panes.length, 1);
  assert.deepEqual(positions(merged).b, { left: 0, top: 0, width: 1200, height: 900 });
});
