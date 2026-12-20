import React, { useLayoutEffect, useRef } from "react";
import { createPortal } from "react-dom";
import { placeMenu } from "./anchored-menu.mjs";

export function SidebarActionMenu({ id, menu, label, onClose, children }) {
  const node = useRef(null);
  const closeRef = useRef(onClose);
  closeRef.current = onClose;
  useLayoutEffect(() => {
    const element = node.current;
    const anchor = menu.anchor;
    if (!element || !anchor?.isConnected) {
      closeRef.current();
      return;
    }
    placeMenu(element, menu);
    element.querySelector("button:not(:disabled)")?.focus({ preventScroll: true });
    const dismiss = (restoreFocus = false) => {
      if (restoreFocus && anchor.isConnected) anchor.focus();
      closeRef.current();
    };
    const outside = (event) => {
      if (!element.contains(event.target) && !anchor.contains(event.target)) dismiss();
    };
    const keydown = (event) => {
      if (event.defaultPrevented) return;
      if (event.key === "Escape" || event.key === "Tab") {
        if (event.key === "Escape") event.preventDefault();
        event.stopPropagation();
        dismiss(event.key === "Escape");
      } else if (["ArrowDown", "ArrowUp", "Home", "End"].includes(event.key)) {
        event.preventDefault();
        const items = [...element.querySelectorAll("button:not(:disabled)")];
        if (!items.length) return;
        const index = items.indexOf(document.activeElement);
        const next = event.key === "Home" ? 0
          : event.key === "End" ? items.length - 1
          : event.key === "ArrowUp" && index < 0 ? items.length - 1
          : (index + (event.key === "ArrowDown" ? 1 : -1) + items.length) % items.length;
        items[next]?.focus();
      }
    };
    const closeCommand = () => dismiss(true);
    const onScroll = (event) => {
      if (!element.contains(event.target)) dismiss();
    };
    document.addEventListener("click", outside, true);
    document.addEventListener("keydown", keydown);
    document.addEventListener("scroll", onScroll, true);
    document.addEventListener("cage-close-modal", closeCommand);
    window.addEventListener("resize", closeCommand);
    return () => {
      document.removeEventListener("click", outside, true);
      document.removeEventListener("keydown", keydown);
      document.removeEventListener("scroll", onScroll, true);
      document.removeEventListener("cage-close-modal", closeCommand);
      window.removeEventListener("resize", closeCommand);
    };
  }, [menu]);

  return createPortal(
    <div
      ref={node}
      id={id}
      className="menu sidebar-action-menu"
      role="menu"
      aria-label={label}
      onClick={event => { if (event.target.closest('[role="menuitem"]')) onClose(); }}
    >
      {children}
    </div>,
    document.body,
  );
}
