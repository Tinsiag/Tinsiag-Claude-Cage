// Keep the click relative to its trigger as the sidebar scrolls or resizes.
export function menuAnchor(event, anchor = event.currentTarget) {
  if (event.type === "contextmenu" && event.button === 2) {
    return { anchor, point: { x: event.clientX, y: event.clientY } };
  }
  if (!event.detail || event.type !== "click") return { anchor };
  return { anchor, offsetX: event.clientX - anchor.getBoundingClientRect().left };
}

// Measure layout dimensions so the opening scale animation cannot shift the menu.
export function placeMenu(element, { anchor, point, offsetX }) {
  const edge = 8, gap = 4;
  const fit = (value, limit) => Math.max(edge, Math.min(value, limit - edge));
  const box = anchor.getBoundingClientRect();
  const left = point?.x ?? (box.left + (offsetX ?? box.width / 2));
  const start = (point?.y ?? box.bottom) + gap;
  const end = (point?.y ?? box.top) - gap;
  const above = end - edge;
  const below = window.innerHeight - start - edge;
  element.style.maxHeight = Math.max(above, below) + "px";
  const width = element.offsetWidth, height = element.offsetHeight;
  const upward = height > below && above > below;
  element.style.transformOrigin = upward ? "left bottom" : "left top";
  element.style.left = fit(left, window.innerWidth - width) + "px";
  element.style.top = fit(upward ? end - height : start, window.innerHeight - height) + "px";
}
