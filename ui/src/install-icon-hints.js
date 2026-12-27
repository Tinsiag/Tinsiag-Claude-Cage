import "./icon-hints.css";

const control = 'button, a[href], [role="button"]';
const image = '[role="img"][aria-label], svg[aria-label]';
const hiddenText = '.sr-only, .visually-hidden';

// Inspect the rendered control: an editor button can lose its caption in a
// narrow pane without any change to the DOM. Treat × and similar glyphs as icons.
function hasCaption(node) {
  for (const child of node.childNodes) {
    if (child.nodeType === Node.TEXT_NODE) {
      if (/[\p{L}\p{N}]/u.test(child.textContent)) return true;
    } else if (child instanceof Element && !child.matches("svg, img, [hidden], [aria-hidden=true], " + hiddenText)) {
      const style = getComputedStyle(child);
      if (style.display !== "none" && style.visibility === "visible" && hasCaption(child)) return true;
    }
  }
  return false;
}

function labelFor(element) {
  const direct = element.getAttribute("data-tip") || element.getAttribute("title") || element.getAttribute("aria-label");
  if (direct) return direct.trim();
  const ids = element.getAttribute("aria-labelledby");
  if (ids) return ids.split(/\s+/).map(id => document.getElementById(id)?.textContent).join(" ").trim();
  // A linked photo or QR code is content. Preserve its native long-press menu.
  const alt = element.matches("button, [role=button]") && element.querySelector("img[alt]")?.alt;
  return (element.querySelector(hiddenText)?.textContent || alt || "").trim();
}

function candidate(node) {
  if (!(node instanceof Element)) return null;
  const element = node.closest(control) || node.closest(image);
  if (!element || element.matches('[aria-hidden="true"]') || !labelFor(element)) return null;
  if (element.matches(control)) {
    if (!element.children.length && !element.textContent.trim() && !element.matches(".icon-button, [data-tip]")) return null;
    if (hasCaption(element)) return null;
  }
  return element;
}

// Shared by the workbench, mobile client and public website.
export function installIconHints() {
  const hint = document.createElement("div");
  hint.className = "icon-hint";
  hint.setAttribute("role", "tooltip");
  hint.hidden = true;
  document.body.append(hint);
  let current = null;
  let savedTitle = null;
  let temporaryLabel = false;
  let hovering = null;
  let focused = null;
  let touchTimer;
  let longPressed = null;
  // A control can stay under the pointer while its label changes, including
  // when another window hides account names.
  const labelObserver = new MutationObserver(() => {
    const element = current;
    // A new label supersedes any title saved before a state/privacy change.
    hide(false);
    if (candidate(element)) show(element);
  });

  function hide(restoreTitle = true) {
    labelObserver.disconnect();
    if (restoreTitle && current && savedTitle !== null && !current.hasAttribute("title")) current.setAttribute("title", savedTitle);
    if (current && temporaryLabel && current.getAttribute("aria-label") === savedTitle) current.removeAttribute("aria-label");
    current = null;
    savedTitle = null;
    temporaryLabel = false;
    hint.hidden = true;
    hint.textContent = "";
  }
  function show(element) {
    if (!element?.isConnected || element.matches('[aria-haspopup="menu"][aria-expanded="true"]')) { hide(); return; }
    if (current === element) return;
    hide();
    current = element;
    savedTitle = element.getAttribute("title");
    hint.textContent = labelFor(element);
    if (savedTitle !== null) {
      if (!element.hasAttribute("aria-label")) { element.setAttribute("aria-label", savedTitle); temporaryLabel = true; }
      element.removeAttribute("title");
    }
    labelObserver.observe(element, { attributeFilter: ["title", "aria-label", "aria-labelledby", "data-tip"] });
    (element.closest("dialog[open]") || document.body).append(hint);
    hint.hidden = false;
    const box = element.getBoundingClientRect();
    const tip = hint.getBoundingClientRect();
    const left = Math.max(8, Math.min(window.innerWidth - tip.width - 8, box.left + (box.width - tip.width) / 2));
    const top = box.bottom + 8 + tip.height <= window.innerHeight ? box.bottom + 8 : Math.max(8, box.top - tip.height - 8);
    hint.style.left = `${left}px`;
    hint.style.top = `${top}px`;
  }
  function over(event) {
    if (event.pointerType === "touch") return;
    hovering = candidate(event.target);
    if (hovering) show(hovering);
  }
  function out(event) {
    if (event.pointerType === "touch" || !hovering || hovering.contains(event.relatedTarget)) return;
    hovering = null;
    if (focused) show(focused); else hide();
  }
  // Script and pointer focus (a dialog focusing its close button) must not pop a hint.
  function keyboardFocus(element) {
    try { return element.matches(":focus-visible"); } catch { return true; }
  }
  function focus(event) {
    const element = candidate(event.target);
    focused = element && keyboardFocus(element) ? element : null;
    if (focused) show(focused);
  }
  function blur(event) { if (focused === event.target) { focused = null; if (hovering) show(hovering); else hide(); } }
  function down(event) {
    longPressed = null;
    if (event.pointerType !== "touch") return;
    clearTimeout(touchTimer);
    hide();
    const element = candidate(event.target);
    if (element) touchTimer = setTimeout(() => { longPressed = element; show(element); }, 500);
  }
  function up() { clearTimeout(touchTimer); }
  function move(event) { if (event.pointerType === "touch") clearTimeout(touchTimer); }
  function click(event) {
    const wasLongPress = longPressed?.contains(event.target);
    if (wasLongPress) { event.preventDefault(); event.stopImmediatePropagation(); }
    longPressed = null;
    if (!wasLongPress) dismiss();
  }
  function contextMenu(event) { if (longPressed?.contains(event.target)) event.preventDefault(); }
  function key(event) { if (event.key === "Escape") dismiss(); }
  function dismiss() { clearTimeout(touchTimer); hovering = null; focused = null; hide(); }
  function visibility() { if (document.hidden) dismiss(); }
  // Removing a React subtree need not dispatch pointerout or focusout.
  const observer = new MutationObserver(() => { if (current && !current.isConnected) dismiss(); });
  observer.observe(document.body, { childList: true, subtree: true });
  document.addEventListener("pointerover", over, true);
  document.addEventListener("pointerout", out, true);
  document.addEventListener("focusin", focus, true);
  document.addEventListener("focusout", blur, true);
  document.addEventListener("pointerdown", down, true);
  document.addEventListener("pointerup", up, true);
  document.addEventListener("pointermove", move, true);
  document.addEventListener("pointercancel", dismiss, true);
  document.addEventListener("keydown", key, true);
  document.addEventListener("click", click, true);
  document.addEventListener("contextmenu", contextMenu, true);
  document.addEventListener("scroll", dismiss, true);
  document.addEventListener("visibilitychange", visibility);
  window.addEventListener("blur", dismiss);
  window.addEventListener("resize", dismiss);
  return () => {
    observer.disconnect();
    dismiss();
    document.removeEventListener("pointerover", over, true);
    document.removeEventListener("pointerout", out, true);
    document.removeEventListener("focusin", focus, true);
    document.removeEventListener("focusout", blur, true);
    document.removeEventListener("pointerdown", down, true);
    document.removeEventListener("pointerup", up, true);
    document.removeEventListener("pointermove", move, true);
    document.removeEventListener("pointercancel", dismiss, true);
    document.removeEventListener("keydown", key, true);
    document.removeEventListener("click", click, true);
    document.removeEventListener("contextmenu", contextMenu, true);
    document.removeEventListener("scroll", dismiss, true);
    document.removeEventListener("visibilitychange", visibility);
    window.removeEventListener("blur", dismiss);
    window.removeEventListener("resize", dismiss);
    hint.remove();
  };
}
