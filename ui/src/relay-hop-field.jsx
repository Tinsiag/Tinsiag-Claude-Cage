import React, { useEffect, useId, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Check, ChevronDown, GripVertical, Layers, X } from "lucide-react";
import { useTranslation } from "./interface-language.mjs";
import { useSelectCursor, useSelectPopup } from "./select-popup";
import {
  MAX_RELAY_NODES,
  RELAY_STRATEGY_FALLBACK,
  hopCandidateIDs,
  isMultiNodeHop,
  sourceUsableRelayCount,
} from "./proxy-route.mjs";

export function RelayHopField({
  id,
  label,
  hop,
  hopIndex,
  route,
  sources,
  usableIDs,
  claimedNodes,
  usedOtherSources,
  liveActiveID,
  routeName,
  sourceName,
  disabled,
  onSelectSource,
  onToggleNode,
  onMoveNode,
  onReorderNode,
  onClear,
}) {
  const tr = useTranslation();
  const listID = useId();
  const rootRef = useRef(null);
  const triggerRef = useRef(null);
  const listRef = useRef(null);
  const [open, setOpen] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const [dragID, setDragID] = useState("");
  const [dragOverID, setDragOverID] = useState("");

  useEffect(() => {
    if (!open) return;
    const onOutside = (event) => {
      if (!rootRef.current?.contains(event.target) && !listRef.current?.contains(event.target)) {
        setOpen(false);
      }
    };
    document.addEventListener("click", onOutside, true);
    return () => document.removeEventListener("click", onOutside, true);
  }, [open]);

  const multiNode = isMultiNodeHop(hop);
  const isSourceMode = Boolean(hop.source_id);
  const isFallback = hop.strategy === RELAY_STRATEGY_FALLBACK;
  const buildOptions = () => {
    const selectedIDs = new Set(isSourceMode ? hopCandidateIDs(hop, route, sources, usableIDs) : hop.node_ids);
    const options = [];
    for (const src of sources) {
      if (usedOtherSources.has(src.id)) continue;
      const count = sourceUsableRelayCount(src, route, hopIndex, usableIDs, sources);
      if (count < 2) continue;
      options.push({
        value: `src:${src.id}`, src, count,
        selected: hop.source_id === src.id,
        disabled: count > MAX_RELAY_NODES,
      });
    }
    for (const src of sources) {
      for (const node of src.nodes) {
        const selected = !node.blocked_reason && selectedIDs.has(node.id);
        const atCap = !selected && !isSourceMode && hop.node_ids.length >= MAX_RELAY_NODES;
        options.push({
          value: `node:${node.id}`, src, node, selected,
          disabled: Boolean(node.blocked_reason || claimedNodes.has(node.id) || atCap || (hopIndex === 0 && node.relay_required)),
        });
      }
    }
    return options;
  };
  const visible = open && !disabled;
  const options = visible ? buildOptions() : [];
  const position = useSelectPopup(visible, triggerRef, listRef, options.length);
  const { active, setCursor, nextValue } = useSelectCursor(visible, listRef, options);
  const current = isSourceMode ? `src:${hop.source_id}` : hop.node_ids.length ? `node:${hop.node_ids[0]}` : null;

  const visibleNodeIDs = expanded ? hop.node_ids : hop.node_ids.slice(0, 6);
  const hiddenCount = hop.node_ids.length - visibleNodeIDs.length;

  const toggle = () => {
    triggerRef.current.focus({ preventScroll: true });
    setCursor(current);
    setOpen(!open);
  };

  const choose = (option) => {
    if (option.disabled) return;
    triggerRef.current.focus({ preventScroll: true });
    setCursor(option.value);
    if (option.node) {
      onToggleNode(option.node.id);
      if (!isSourceMode && hop.node_ids.length === 0) setOpen(false);
    } else {
      onSelectSource(option.src.id);
      setOpen(false);
    }
  };

  const handleKeyDown = (event) => {
    if (disabled || event.nativeEvent.isComposing) return;
    const { key } = event;
    if (key === "Escape" && visible) {
      event.preventDefault();
      event.stopPropagation();
      setOpen(false);
      triggerRef.current.focus({ preventScroll: true });
    } else if (key === "Tab") {
      setOpen(false);
    } else if (event.target !== triggerRef.current) {
      return;
    } else if (key === "Enter" || key === " ") {
      event.preventDefault();
      if (visible && active >= 0) choose(options[active]);
      else toggle();
    } else if (["ArrowUp", "ArrowDown", "Home", "End"].includes(key)) {
      event.preventDefault();
      setCursor(nextValue(key, current, visible ? options : buildOptions()));
      setOpen(true);
    }
  };

  return (
    <div ref={rootRef} className="proxy-hop-field" onKeyDown={handleKeyDown}>
      <div
        id={id}
        ref={triggerRef}
        role="combobox"
        tabIndex={disabled ? -1 : 0}
        aria-label={label}
        aria-expanded={visible}
        aria-controls={visible ? listID : undefined}
        aria-activedescendant={active >= 0 ? `${listID}-${active}` : undefined}
        aria-disabled={disabled}
        className={`proxy-hop-box${visible ? " is-open" : ""}${disabled ? " is-disabled" : ""}`}
        onClick={(event) => {
          if (!disabled && !event.target.closest("button")) toggle();
        }}
      >
        <div className="proxy-hop-tokens">
          {isSourceMode ? (
            <span className="proxy-hop-token is-source">
              <Layers size={12} aria-hidden="true" />
              <strong className="proxy-hop-token-name">{sourceName(hop.source_id)}</strong>
              <span className="proxy-hop-token-meta">{tr("整份订阅")}</span>
              <button
                type="button"
                className="proxy-hop-token-btn"
                disabled={disabled}
                aria-label={tr("移出候选池 {0}", sourceName(hop.source_id))}
                onClick={() => onClear()}
              >
                <X size={11} />
              </button>
            </span>
          ) : hop.node_ids.length === 0 ? (
            <span className="proxy-hop-placeholder">
              {tr("选择中转节点，或整份订阅（支持多选）")}
            </span>
          ) : (
            <>
              {visibleNodeIDs.map((nid, pos) => {
                const name = routeName(nid);
                const missing = !usableIDs.has(nid);
                const isLive = multiNode && liveActiveID === nid;
                const showOrder = multiNode && isFallback;
                const canDrag = showOrder && !disabled;
                const isDragging = dragID === nid;
                const isDragOver = dragOverID === nid && dragID && dragID !== nid;
                return (
                  <span
                    key={nid}
                    draggable={canDrag}
                    tabIndex={canDrag ? 0 : undefined}
                    title={canDrag ? tr("拖动调整优先级") : undefined}
                    className={`proxy-hop-token${isLive ? " is-live" : ""}${missing ? " is-missing" : ""}${canDrag ? " is-draggable" : ""}${isDragging ? " is-dragging" : ""}${isDragOver ? " is-drag-over" : ""}`}
                    onClick={(event) => {
                      if (canDrag) event.stopPropagation();
                    }}
                    onDragStart={(event) => {
                      if (!canDrag) return;
                      setDragID(nid);
                      setDragOverID("");
                      event.dataTransfer.effectAllowed = "move";
                      try { event.dataTransfer.setData("text/plain", nid); } catch {}
                    }}
                    onDragOver={(event) => {
                      if (!canDrag || !dragID || dragID === nid) return;
                      event.preventDefault();
                      event.dataTransfer.dropEffect = "move";
                      if (dragOverID !== nid) setDragOverID(nid);
                    }}
                    onDragLeave={() => {
                      if (dragOverID === nid) setDragOverID("");
                    }}
                    onDrop={(event) => {
                      if (!canDrag) return;
                      event.preventDefault();
                      event.stopPropagation();
                      const sourceID = dragID || event.dataTransfer.getData("text/plain");
                      setDragID("");
                      setDragOverID("");
                      if (sourceID && sourceID !== nid) {
                        onReorderNode?.(sourceID, nid);
                      }
                    }}
                    onDragEnd={() => {
                      setDragID("");
                      setDragOverID("");
                    }}
                    onKeyDown={(event) => {
                      if (!canDrag) return;
                      if (event.key === "ArrowLeft" || event.key === "ArrowUp") {
                        event.preventDefault();
                        event.stopPropagation();
                        onMoveNode?.(nid, -1);
                      } else if (event.key === "ArrowRight" || event.key === "ArrowDown") {
                        event.preventDefault();
                        event.stopPropagation();
                        onMoveNode?.(nid, 1);
                      }
                    }}
                  >
                    {canDrag && <GripVertical size={11} className="proxy-hop-token-grip" aria-hidden="true" />}
                    {showOrder && (
                      <span className="proxy-hop-token-rank">
                        {pos === 0 ? tr("首选") : pos + 1}
                      </span>
                    )}
                    {isLive && <span className="proxy-relay-live-dot" aria-hidden="true" />}
                    <span className="proxy-hop-token-name" title={name}>{name}</span>
                    <button
                      type="button"
                      className="proxy-hop-token-btn"
                      disabled={disabled}
                      aria-label={tr("移出候选池 {0}", name)}
                      title={tr("移出候选池")}
                      onClick={(event) => {
                        event.stopPropagation();
                        onToggleNode(nid);
                      }}
                    >
                      <X size={11} />
                    </button>
                  </span>
                );
              })}
              {hiddenCount > 0 && (
                <button
                  type="button"
                  className="proxy-hop-more-btn"
                  onClick={() => setExpanded(true)}
                >
                  {tr("+{0} 更多", hiddenCount)}
                </button>
              )}
              {expanded && hop.node_ids.length > 6 && (
                <button
                  type="button"
                  className="proxy-hop-more-btn"
                  onClick={() => setExpanded(false)}
                >
                  {tr("收起")}
                </button>
              )}
              {hop.node_ids.length === 1 && (
                <span className="proxy-hop-add-hint">{tr("+ 可继续添加备用")}</span>
              )}
            </>
          )}
        </div>
        <div className="proxy-hop-box-end">
          {hop.node_ids.length >= 2 && (
            <button
              type="button"
              className="proxy-hop-clear-btn"
              disabled={disabled}
              onClick={() => onClear()}
            >
              {tr("清空")}
            </button>
          )}
          <button
            type="button"
            className="proxy-hop-chevron-btn"
            tabIndex={-1}
            disabled={disabled}
            aria-label={tr("{0}选项", label)}
            onClick={toggle}
          >
            <ChevronDown size={14} aria-hidden="true" />
          </button>
        </div>
      </div>

      {visible && createPortal(
        <div
          id={listID}
          ref={listRef}
          role="listbox"
          aria-multiselectable="true"
          aria-label={tr("{0}选项", label)}
          className="inline-select-list proxy-hop-dropdown"
          style={position}
          onMouseDown={(event) => event.preventDefault()}
        >
          {options.map((option, index) => {
            const { node, src, count, selected, disabled: unavailable } = option;
            const prev = options[index - 1];
            const startGroup = node ? !prev?.node || prev.src !== src : !prev;
            return (
              <React.Fragment key={option.value}>
                {startGroup && (
                  <span className="inline-select-group" aria-hidden="true">
                    {node ? src.name : tr("整份订阅（自动切换）")}
                  </span>
                )}
                <span
                  id={`${listID}-${index}`}
                  role="option"
                  data-value={node?.id ?? option.value}
                  data-active={index === active || undefined}
                  aria-selected={selected}
                  aria-disabled={unavailable}
                  className={`proxy-hop-option${node ? "" : " is-source-option"}`}
                  onClick={() => choose(option)}
                >
                  {node ? (
                    <span className="proxy-hop-option-main">
                      <span className={`proxy-hop-option-check${selected ? " is-checked" : ""}`}>
                        {selected && <Check size={11} aria-hidden="true" />}
                      </span>
                      <span dir="auto">
                        {node.blocked_reason ? tr("{0}（需迁移）", node.name) : node.name}
                      </span>
                    </span>
                  ) : (
                    <>
                      <span className="proxy-hop-option-main">
                        <Layers size={13} aria-hidden="true" />
                        <span dir="auto">{src.name}</span>
                      </span>
                      <span className="proxy-hop-option-tail">
                        <small>
                          {unavailable ? tr("超过 300 上限") : tr("{0} 节点", count)}
                        </small>
                        {selected && <Check size={14} aria-hidden="true" />}
                      </span>
                    </>
                  )}
                </span>
              </React.Fragment>
            );
          })}
        </div>,
        document.body,
      )}
    </div>
  );
}
