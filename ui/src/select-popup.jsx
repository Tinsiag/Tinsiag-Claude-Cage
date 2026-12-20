import { useEffect, useLayoutEffect, useState } from "react";

// A select's list can be mounted on document.body, outside its parent menu.
export function inSelectPopup(root, target) {
  const list = target.closest?.('[role="listbox"]');
  if (!list?.id || !root) return false;
  return Array.from(root.querySelectorAll('[role="combobox"][aria-controls]'))
    .some(control => control.getAttribute("aria-controls") === list.id);
}

// Keep keyboard navigation inside the list. Scrolling the whole document
// into view would also move the underlying settings panel.
export function useSelectCursor(visible, list, items) {
  const [cursor, setCursor] = useState(null);
  const active = items.findIndex(item => item.value === cursor && !item.disabled);
  useEffect(() => {
    if (!visible || active < 0) return;
    const box = list.current;
    const row = box.querySelector("[data-active]");
    const bottom = row.offsetTop + row.offsetHeight;
    if (row.offsetTop < box.scrollTop) box.scrollTop = row.offsetTop;
    else if (bottom > box.scrollTop + box.clientHeight)
      box.scrollTop = bottom - box.clientHeight;
  }, [visible, active, list]);

  const nextValue = (key, selected, choices = items) => {
    const enabled = choices.filter(item => !item.disabled);
    if (key === "Home") return enabled[0]?.value ?? null;
    if (key === "End") return enabled.at(-1)?.value ?? null;
    if (!visible && selected != null) return enabled.find(item => item.value === selected)?.value ?? null;
    const index = enabled.findIndex(item => item.value === cursor);
    const next = Math.min(enabled.length - 1, Math.max(0, index + (key === "ArrowUp" ? -1 : 1)));
    return enabled[next]?.value ?? null;
  };
  return { active, setCursor, nextValue };
}

// Both desktop and mobile mount the list outside scroll/overflow containers.
export function useSelectPopup(visible, control, list, count) {
  const [position, setPosition] = useState(null);
  useLayoutEffect(() => {
    if (!visible) return;
    const place = () => {
      const rect = control.current.getBoundingClientRect();
      const style = getComputedStyle(control.current);
      const gap = 4, margin = 8;
      const below = window.innerHeight - rect.bottom - gap - margin;
      const above = rect.top - gap - margin;
      const upward = below < Math.min(list.current.scrollHeight + 8, 224) && above > below;
      const maxHeight = Math.max(40, Math.min(280, upward ? above : below));
      const width = Math.min(rect.width, window.innerWidth - margin * 2);
      const height = Math.min(list.current.scrollHeight + 8, maxHeight);
      const next = { position: "fixed", zIndex: 10000, boxSizing: "border-box", margin: 0, left: Math.max(margin, Math.min(rect.left, window.innerWidth - width - margin)), top: upward ? Math.max(margin, rect.top - gap - height) : rect.bottom + gap, width, maxHeight, fontFamily: style.fontFamily, fontSize: style.fontSize, lineHeight: style.lineHeight };
      for (const key of ["--ink", "--paper", "--line", "--selected", "--focus", "--muted", "--control-cursor"]) next[key] = style.getPropertyValue(key);
      setPosition(next);
    };
    const scroll = event => { if (!list.current?.contains(event.target)) place(); };
    place();
    const observer = new ResizeObserver(place);
    observer.observe(control.current);
    window.addEventListener("resize", place);
    document.addEventListener("scroll", scroll, true);
    return () => { observer.disconnect(); window.removeEventListener("resize", place); document.removeEventListener("scroll", scroll, true); };
  }, [visible, control, list, count]);
  return position || { visibility: "hidden" };
}
