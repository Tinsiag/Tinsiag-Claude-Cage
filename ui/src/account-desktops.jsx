import React, { useRef, useState, useEffect, useLayoutEffect, useMemo, useCallback, forwardRef, useImperativeHandle } from "react";
import { createPortal } from "react-dom";
import { accountNamesHidden, useAccountPrivacy } from "./account-privacy";
import { anonymousDesktop, desktopRowLabel, originalDesktop } from "./account-privacy-state.mjs";
import {
  ChevronDown,
  ChevronRight,
  Monitor,
  Columns2,
  Maximize,
  Minimize,
  ScanSearch,
  Power,
  RefreshCw,
  X,
} from "lucide-react";
import RFB from "../.generated/novnc/core/rfb.js";
import { api, native, nativeAvailable } from "./api";
import { AccountIconNumber } from "./agent-icon";
import { ClaudeDesktop } from "./claude-desktop";
import { DesktopProgress } from "./claude-desktop-progress";
import { BrowserUploads } from "./browser-uploads";
import { ProjectDialog } from "./project-dialog";
import { sendFiles } from "./file-transfer";
import { prepareClipboardPaste, sendImage } from "./image-transfer";
import { shareClipboard } from "./shared-clipboard.mjs";
import { accountTextInput } from "./desktop-text-input.mjs";
import { desktopInputChannel } from "./desktop-input-channel.mjs";
import { installRemoteInput } from "./remote-input";
import { guestKeys } from "./guest-keys.mjs";
import { DisplaySizeWarning } from "./display-size-warning";
import { useDisplayRetention } from "./window-visibility";
import { workbenchHasFocus, followDisplaySize, limitDisplayHandshake } from "./remote-display.mjs";
import { isRemoteClient, runtimeSocketURL } from "./client-context.mjs";
import { translate, useTranslation } from "./interface-language.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import {
  accountInstance,
  desktopClipboardState,
  desktopInstances,
  desktopMergeNoticeTarget,
  desktopTitle as title,
  flatDesktopTooltip,
  hasDefaultDesktop,
  isMultiDesktopMode,
  showDefaultDesktop,
  pasteActiveDesktopPane,
  soleDesktopInstance,
} from "./account-desktop-state.mjs";
import { ProgressBar } from "./progress-bar";

import { hideDesktop, emptyLayout, placeDesktop, refreshDesktopLayout, resizeDesktop, singleDesktop } from "./desktop-layout.mjs";
import { useTabDrag } from "./workspace-tabs";
import { closestSplitEdge, terminalGeometry } from "./terminal-splits.mjs";
import { SplitDivider, useSplitSize } from "./terminal-split-view";

const entry = (id) => "/desktop-instances/" + id;

function DesktopAccountLabel({ account }) {
  return <>
    <Monitor size={20} strokeWidth={1.75} aria-hidden="true">
      {account.number > 0 && <AccountIconNumber number={account.number} y={10} />}
    </Monitor>
    <span className="account-desktop-label">{desktopRowLabel(account)}</span>
  </>;
}

function DesktopRowAction({ label, icon: Icon, disabled, className = "", onClick, ...props }) {
  return (
    <button
      type="button"
      className={`icon-button ${className}`.trim()}
      aria-label={label}
      title={label}
      disabled={disabled}
      onClick={onClick}
      {...props}
    >
      <Icon size={14} />
    </button>
  );
}

export function InstanceGroupHeader({ icon: Icon, label, accessibleLabel, expanded, active, onToggle, children }) {
  return (
    <div className={"account-desktop-row instance-group-header" + (active ? " active" : "")}>
      <button type="button" className="sidebar-link" aria-label={accessibleLabel} aria-expanded={expanded} onClick={onToggle}>
        <Icon size={17} />
        <span className="instance-group-label">{label}</span>
        {expanded ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
      </button>
      {children}
    </div>
  );
}

export function useAccountDesktops(onShow, onHide, notify, confirm, visible, revision, onDefaultRemoved, preload = false) {
  const hideNames = useAccountPrivacy();
  const tr = useTranslation();
  const [expanded, setExpanded] = useState(false);
  const [catalog, setCatalog] = useState(null);
  const [browserWindows, setBrowserWindows] = useState({});
  const [layout, setLayout] = useState(emptyLayout);
  const [preview, setPreview] = useState(null);
  const [marker, setMarker] = useState(null);
  const isBrowser = pane => pane.browser_only || browserWindows[pane.id];
  const [pending, setPending] = useState("");
  const [installID, setInstallID] = useState("");
  const lock = useRef(false);
  const loading = useRef(null);
  const catalogRef = useRef(catalog);
  catalogRef.current = catalog;
  const layoutRef = useRef(layout);
  layoutRef.current = layout;
  const visibleRef = useRef(visible);
  visibleRef.current = visible;
  const previousDefaultRedirect = useRef(null);
  const notifyRef = useRef(notify);
  notifyRef.current = notify;
  const onHideRef = useRef(onHide);
  onHideRef.current = onHide;
  const onDefaultRemovedRef = useRef(onDefaultRemoved);
  onDefaultRemovedRef.current = onDefaultRemoved;
  useEffect(() => () => { loading.current = null; }, []);
  const refresh = useCallback(async function readCatalog(background = false, silent = false) {
    const read = { request: api("/desktop-instances"), refreshAgain: false };
    loading.current = read;
    const current = () => loading.current === read && !read.refreshAgain;
    try {
      const next = await read.request;
      if (next.instances) next.instances = next.instances.map(item => accountInstance(item, next.accounts));
      // A newer request owns the rendered list, but the caller may still
      // need this response to focus a specific authorized instance.
      if (!current()) return next;
      const nextDefaultRedirect = next?.redirects?.default || "";
      if (previousDefaultRedirect.current !== null) {
        const merged = desktopMergeNoticeTarget(previousDefaultRedirect.current, next);
        if (merged) {
          notifyRef.current(translate("默认 Desktop 与 {0} 为同一账号，已合并到该实例。", title(accountNamesHidden() ? anonymousDesktop(merged, translate) : merged)));
        }
      }
      previousDefaultRedirect.current = nextDefaultRedirect;
      setCatalog(next);
      const previous = layoutRef.current;
      const viewing = Boolean(visibleRef.current);
      const updated = refreshDesktopLayout(previous, next, viewing);
      if (viewing && !updated.tree) {
        if (next.default_removed) onDefaultRemovedRef.current?.();
        const mergedToDefault = previous.panes.some(p => next.redirects?.[p.id] === "default");
        if (next.default_removed || (previous.tree && !mergedToDefault)) onHideRef.current?.();
      }
      setLayout(old => old === previous ? updated : refreshDesktopLayout(old, next, viewing));
      return next;
    } catch (e) {
      if (current() && !silent && !(background && e.status === 409)) notifyRef.current(e.message);
    } finally {
      if (loading.current === read) {
        loading.current = null;
        if (read.refreshAgain) void readCatalog(true);
      }
    }
  }, []);
  // A click during startup can join the preload. Mutations always refresh
  // from the server, even when the first read hasn't finished.
  const getCatalog = async () => {
    if (catalogRef.current) return catalogRef.current;
    if (!loading.current) return refresh();
    try {
      return await loading.current.request;
    } catch (error) {
      notifyRef.current(error.message);
    }
  };
  // Guest login and window lifecycle events advance the revision in the
  // normal workbench status response. Idle panes need no extra SSH polling.
  useEffect(() => {
    if (expanded || visible) void refresh(true);
    else if (preload) void refresh(true, true);
  }, [expanded, visible, preload, revision, refresh]);
  useEffect(() => {
    if (!visible || !expanded || (marker?.id && !layout.panes.some(p => p.id === marker.id))) setMarker(null);
  }, [visible, expanded, layout.panes, marker?.id]);
  const focus = id => {
    requestAnimationFrame(() => document.getElementById("desktop-pane-" + id)?.querySelector("canvas")?.focus());
  };
  function selectBrowser(account) {
    if (!account.running || !account.browser_only) return act(account, "browser");
    if (lock.current) return;
    // The guest already has a standalone browser window. Only move the
    // workbench viewport; explicit open/URL actions still go through the job.
    setInstallID("");
    setLayout(singleDesktop(originalDesktop(account)));
    onShow();
    focus(account.id);
    return true;
  }
  function hidePane(id) {
    const current = layoutRef.current;
    if (!current.panes.some(p => p.id === id)) return;
    setMarker(null);
    const next = hideDesktop(current, id);
    setLayout(next);
    if (!next.tree) onHide();
    else if (current.focus === id) focus(next.focus);
  }
  async function act(account, action, placement = false, create = false, anchor = null, url) {
    if (lock.current) return;
    const unassigned = account.unassigned;
    lock.current = true;
    account = originalDesktop(account);
    try {
      if (
        action === "stop" &&
        !(await confirm({
          title: translate("关闭 {0}？", title(hideNames ? anonymousDesktop(account, translate) : account)),
          privateTitle: translate("关闭 {0}？", title(anonymousDesktop(account, translate))),
          body: translate(account.browser_profile ? "关闭前请先保存该浏览器和 Desktop 中的工作。" : "请先保存这个 Desktop 中的工作。"),
          confirm: translate("关闭实例"),
          anchor,
        }))
      )
        return;
      setMarker(null);
      setPending(account.id);
      if (unassigned) {
        const registered = await api("/claude-account-browsers", account.id ? { account_id: account.id } : {});
        account = accountInstance(registered, catalogRef.current?.accounts);
        setPending(account.id);
      }
      if (create) {
        account = accountInstance(await api("/desktop-instances", {account_id: account.id}), catalogRef.current?.accounts);
        setPending(account.id);
      }
      // A retained account or a running browser does not imply that the
      // Desktop package survived an environment rebuild.
      if (action === "start" && account.id !== "default" && (!account.running || account.browser_only)) {
        const desktop = await api("/claude-desktop");
        if (desktop.installed === false) {
          setInstallID(account.id);
          setLayout(singleDesktop(account));
          onShow();
          return true;
        }
      }
      const showAccount = old => {
        const existing = old.panes.some(p => p.id === account.id);
        if (action !== "start") return existing ? placeDesktop(old, account) : singleDesktop(account);
        if (placement === true) {
          const catalog = catalogRef.current;
          const fallback = catalog?.instances?.find(item => item.id === "default") ||
            { id: "default", label: translate("默认 Desktop") };
          const base = old.tree || !hasDefaultDesktop(catalog) ? old : singleDesktop(fallback);
          return placeDesktop(base, account, { key: base.focus, side: account.id === "default" ? "left" : "right" });
        }
        if (!placement && !existing && old.panes.some(isBrowser)) {
          return singleDesktop(account);
        }
        return placeDesktop(old, account, placement || null);
      };
      if (action === "start" && (account.id === "default" ||
          (account.running && !account.browser_profile && installID !== account.id &&
           (placement || layoutRef.current.panes.some(p => p.id === account.id))))) {
        setInstallID("");
        setLayout(showAccount);
        onShow();
        focus(account.id);
        return true;
      }
      const switching = account.running && (action === "start" || action === "browser");
      if (action !== "focus") {
        let job = await api(entry(account.id) + "/" + action, url ? { url } : {});
        // The controller can wake this request as soon as focus is confirmed.
        // Older controllers ignore wait and continue with normal polling.
        if (switching && job.running) job = await api("/agent/jobs/" + job.id + "?wait=1");
        let delay = switching ? 150 : 500;
        while (job.running) {
          await new Promise((resolve) => setTimeout(resolve, delay));
          delay = Math.min(delay * 2, 500);
          job = await api("/agent/jobs/" + job.id);
        }
        if (job.error || job.canceled) throw new Error(translate(job.error || "操作已取消"));
      }
      // A cold start assigns a new generation. Mount only that display,
      // otherwise the catalog refresh immediately tears down its first stream.
      const coldStart = (action.startsWith("browser") || action === "start") && !account.running;
      if (coldStart) {
        const next = await refresh();
        account = next?.instances?.find(item => item.id === account.id) || account;
      }
      setBrowserWindows(previous => ({ ...previous,
        [account.id]: account.browser_profile && (action.startsWith("browser") || action === "focus"),
      }));
      if (action !== "stop") {
        setInstallID("");
        setLayout(showAccount);
        onShow();
      } else {
        hidePane(account.id);
      }
      // A confirmed switch can accept input immediately. During a burst,
      // discard the older snapshot and inspect ownership once more at the
      // end. Explicit mutations and lifecycle events still read immediately.
      if (switching && loading.current) loading.current.refreshAgain = true;
      else if (switching) void refresh(true);
      else if (!coldStart) await refresh();
      if (action !== "stop") focus(account.id);
      return true;
    } catch (e) {
      notify(e.message);
    } finally {
      lock.current = false;
      setPending("");
    }
  }
  async function restoreDefault() {
    if (lock.current) return;
    await confirm({
      title: translate("恢复默认 Desktop"),
      body: translate("旧默认 Desktop 的本机应用资料会归档。恢复后可在电脑上重新登录，再从手机打开默认 Desktop。"),
      confirm: translate("恢复默认 Desktop"),
      submit: async () => {
        if (lock.current) throw new Error(translate("另一个操作仍在进行，请稍候"));
        lock.current = true;
        setPending("restore-default");
        try {
          await api("/desktop-instances/restore-default", {confirm:true});
          await refresh();
        } finally {
          lock.current = false;
          setPending("");
        }
      },
    });
  }
  // Project only the view. Account IDs and the controller's stored names are
  // used for actions and are never replaced by a placeholder in the registry.
  const visibleCatalog = useMemo(() => !hideNames || !catalog ? catalog : {
    ...catalog, accounts: catalog.accounts?.map(item => anonymousDesktop(item, tr)), instances: catalog.instances?.map(item => anonymousDesktop(item, tr)),
  }, [catalog, hideNames, tr]);
  const panes = useMemo(() => hideNames ? layout.panes.map(p => anonymousDesktop(p, tr)) : layout.panes,
    [layout.panes, hideNames, tr]);
  const supportsLayout = isMultiDesktopMode(catalog) || panes.length > 1 || panes.some(p => p.id !== "default" && !isBrowser(p));
  const zoom = id => {
    setMarker(null);
    setLayout(old => old.panes.length > 1 && old.panes.some(p => p.id === id)
      ? { ...old, focus: id, zoom: !old.zoom || old.focus !== id } : old);
    focus(id);
  };
  return {
    expanded,
    catalog: visibleCatalog,
    installID,
    isBrowser,
    panes,
    layout: { ...layout, panes },
    activeID: layout.focus || "default",
    supportsLayout,
    canHide: supportsLayout && panes.some(pane => pane.id === layout.focus && !isBrowser(pane)),
    preview,
    setPreview,
    marker: preview ? null : marker,
    setMarker,
    zoom,
    move(account, drop) {
      if (drop.zoom) return zoom(account.id);
      if (drop.key === account.id) {
        setMarker(null);
        return;
      }
      if (!panes.some(p => p.id === account.id) || isBrowser(account) || (!account.running && account.id !== "default")) {
        return act(account, "start", drop);
      }
      setMarker(null);
      setLayout(old => placeDesktop(old, originalDesktop(account), drop));
      focus(account.id);
    },
    focusPane: id => setLayout(old => old.focus === id || !old.panes.some(p => p.id === id)
      ? old : { ...old, focus: id }),
    resize: (id, ratio) => setLayout(old => resizeDesktop(old, id, ratio)),
    pending,
    selectBrowser,
    act,
    restoreDefault,
    getCatalog,
    refresh,
    hidePane,
    clear: () => { setInstallID(""); setLayout(emptyLayout); },
    toggle: () => {
      setExpanded(!expanded);
    },
  };
}

export function DesktopList({ model, disabled, showDisabled = disabled, selected, defaultRunning = false, onDefault, onDefaultStop }) {
  const tr = useTranslation();
  const { catalog, expanded, panes, pending } = model;
  const instances = desktopInstances(catalog);
  const multiMode = isMultiDesktopMode(catalog);
  const showDefault = showDefaultDesktop(catalog);
  const original = instances.find((a) => a.id === "default");
  const defaultEntry = original || { id: "default", label: tr("默认 Desktop") };
  const isDefaultRunning = Boolean(defaultEntry.running || defaultRunning);
  const otherInstances = catalog?.supported ? instances.filter((a) => a.id !== "default") : [];
  const { drag, handlers } = useTabDrag(desktopDrag(model, rowsByID, disabled || !selected));
  const { marker, setMarker, layout } = model;
  const identify = id => ({
    onPointerEnter: e => {
      if (e.pointerType === "mouse" && !e.buttons && !marker?.pinned) setMarker({ id });
    },
    onPointerLeave: () => setMarker(old => old?.pinned ? old : null),
    onClick: () => setMarker(marker?.pinned && marker.id === id ? null : { id, pinned: true }),
  });
  function rowsByID(id) { return id === "default" ? defaultEntry : instances.find(item => item.id === id); }
  const focusRowActions = (event) => {
    event.preventDefault();
    event.currentTarget.focus();
    event.currentTarget.parentElement?.querySelector(":is(.terminal-row-actions, .instance-actions) button:not(:disabled)")?.focus();
  };
  if (!multiMode) {
    const sole = soleDesktopInstance(catalog);
    const isDefaultSole = !sole || sole.id === "default";
    const isSoleRunning = isDefaultSole ? isDefaultRunning : Boolean(sole.running);
    const isSolePending = pending === (sole?.id || "default");
    const flatSelected = Boolean(selected);
    const hasCustomDefault = Boolean(
      isDefaultSole &&
        sole &&
        (sole.number > 0 || (sole.label && sole.label !== tr("默认 Desktop") && sole.label !== "默认 Desktop")),
    );
    const showStop = isSoleRunning && (isDefaultSole ? Boolean(onDefaultStop) : true);
    const openSole = () => {
      if (isDefaultSole) onDefault();
      else void model.act(sole, "start");
    };
    const stopSole = (event) => {
      if (isDefaultSole) onDefaultStop(hasCustomDefault ? sole : null, event.currentTarget);
      else void model.act(sole, "stop", false, false, event.currentTarget);
    };
    return (
      <div className="account-desktop-nav">
        <div className={`account-desktop-row ${flatSelected ? "active" : ""}`}>
          <button
            type="button"
            className="sidebar-link"
            title={flatDesktopTooltip(sole, tr("默认 Desktop"))}
            aria-current={flatSelected ? "page" : undefined}
            disabled={Boolean(pending) || (isDefaultSole && isSoleRunning ? showDisabled : disabled)}
            onClick={openSole}
            onContextMenu={focusRowActions}
            onKeyDown={(event) => {
              if (event.key === "F10" && event.shiftKey) focusRowActions(event);
            }}
          >
            <Monitor size={17} />
            <span className="instance-group-label">Claude Desktop</span>
            {isSolePending || isSoleRunning ? (
              <span className="account-desktop-status" aria-hidden="true">
                {isSolePending ? "…" : "●"}
              </span>
            ) : null}
          </button>
          {showStop && (
            <div className="instance-actions" role="group" aria-label={tr("{0} 的操作", "Claude Desktop")}>
              <DesktopRowAction label={tr("关闭应用")} icon={Power} disabled={Boolean(pending) || disabled} onClick={stopSole} />
            </div>
          )}
        </div>
      </div>
    );
  }
  // The original display has its own actions, but once bound it belongs
  // beside the same accounts as its browser. Leave the registry untouched.
  const rows = showDefault ? [defaultEntry, ...otherInstances] : otherInstances;
  const accountOrder = new Map(catalog?.accounts?.map((account, index) => [account.id, index]));
  const position = (item) => accountOrder.get(item.account_id) ?? (item.id === "default" ? -1 : accountOrder.size);
  rows.sort((a, b) => position(a) - position(b));
  const headerSelected = selected && (!expanded || !panes.length);
  return (
    <div className="account-desktop-nav" onKeyDown={event => {
      if (event.key !== "Escape") return;
      if (marker) setMarker(null);
      else if (layout.zoom) model.zoom(layout.focus);
    }}>
      <InstanceGroupHeader icon={Monitor} label="Claude Desktop" expanded={expanded} active={headerSelected}
        onToggle={model.toggle}>
        {expanded && selected && panes.length > 1 && !layout.zoom &&
          <DesktopRowAction icon={ScanSearch} label={tr("识别所有分屏")} aria-pressed={!!marker?.pinned && !marker.id}
            {...identify("")} />}
      </InstanceGroupHeader>
      {drag && <DesktopGhost drag={drag} account={rowsByID(drag.id)} joined={model.preview?.joined} />}
      {expanded && (
        <div className="account-desktop-list">
          {rows.map((a) => {
            const isDefault = a.id === "default";
            const opened = panes.some((p) => p.id === a.id && !model.isBrowser(p));
            const shown = selected && opened && model.installID !== a.id && (!layout.zoom || layout.focus === a.id);
            const active = shown && marker?.id === a.id;
            const running = isDefault ? isDefaultRunning : a.running;
            const locate = shown && running ? identify(a.id) : {};
            const showBeside = catalog?.supported && !opened && (panes.some(p => p.id !== a.id) || (!panes.length && !isDefault && showDefault));
            const canStop = running && (!isDefault || Boolean(onDefaultStop));
            const status = running ? tr("· 运行中") : tr("· 未启动");
            return (
              <div className={`account-desktop-row ${active ? "active located" : ""}`} key={a.id}
                onPointerEnter={locate.onPointerEnter} onPointerLeave={locate.onPointerLeave}>
                <button
                  type="button"
                  title={isDefault ? title(a) : `${title(a)} ${status}`}
                  aria-label={isDefault ? undefined : `${title(a)} ${pending === a.id ? tr("· 处理中") : status}`}
                  aria-pressed={active && !!marker?.pinned}
                  className={"sidebar-link desktop-drag-source" + (drag?.id === a.id ? " dragging" : "")}
                  {...handlers(a)}
                  disabled={Boolean(pending) || (isDefault && running ? showDisabled : disabled)}
                  onClick={locate.onClick || (() => selected && opened && layout.zoom ? model.zoom(a.id) : model.act(a, "start"))}
                  onContextMenu={focusRowActions}
                  onKeyDown={(event) => {
                    if (event.key === "F10" && event.shiftKey) focusRowActions(event);
                  }}
                >
                  <DesktopAccountLabel account={a} />
                  {pending === a.id || running ? <span className="account-desktop-status" aria-hidden="true">{pending === a.id ? "…" : "●"}</span> : null}
                </button>
                {(showBeside || canStop || shown) && (
                  <div className="terminal-row-actions" role="group" aria-label={tr("{0} 的操作", title(a))}>
                    {showBeside && (
                      <DesktopRowAction
                        label={tr("并排打开")}
                        icon={Columns2}
                        disabled={Boolean(pending) || disabled}
                        onClick={() => model.act(a, "start", true)}
                      />
                    )}
                    {shown && panes.length > 1 &&
                      <DesktopRowAction icon={layout.zoom ? Minimize : Maximize}
                        label={layout.zoom ? tr("还原分屏") : tr("放大到工作区")}
                        disabled={!!pending} onClick={() => model.zoom(a.id)} />}
                    {shown && <DesktopRowAction icon={X} label={tr("移出工作区，保持运行")} disabled={!!pending} onClick={() => model.hidePane(a.id)} />}
                    {canStop && (
                      <DesktopRowAction
                        label={tr("关闭")}
                        icon={Power}
                        disabled={Boolean(pending) || disabled}
                        onClick={(event) => isDefault
                          ? onDefaultStop(a, event.currentTarget)
                          : model.act(a, "stop", false, false, event.currentTarget)}
                      />
                    )}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

function desktopDrop(id, { clientX: x, clientY: y }) {
  const zoom = document.querySelector(".desktop-zoom-target")?.getBoundingClientRect();
  if (zoom && x >= zoom.left && x <= zoom.right && y >= zoom.top && y <= zoom.bottom) return { zoom: true };
  const pane = document.elementFromPoint(x, y)?.closest("[data-desktop-id]");
  if (!pane) return {};
  const key = pane.dataset.desktopId;
  const [side, distance] = closestSplitEdge(pane.getBoundingClientRect(), x, y);
  return key !== id && distance < 0.25 ? { key, side } : { key };
}

function desktopDrag(model, find, disabled) {
  return {
    enabled: () => !disabled && !model.pending && model.supportsLayout && !model.layout.zoom,
    clear: () => model.setPreview(null),
    onHover(id, event) {
      const drop = desktopDrop(id, event);
      model.setPreview(old => {
        const joined = drop.key === id || (old?.id === id && old.joined);
        return old?.id === id && old.key === drop.key && old.side === drop.side && old.zoom === drop.zoom
          ? old : { ...drop, id, joined };
      });
      return drop;
    },
    onDrop(id, event) {
      const drop = desktopDrop(id, event);
      const account = find(id);
      if ((drop.key || drop.zoom) && account && !model.pending && !disabled) model.move(account, drop);
    },
  };
}

// Sample the viewer once on pickup. The thumbnail stays in this window
// and is discarded with the drag, including Escape and lost capture.
function DesktopGhost({ drag, account, joined }) {
  const thumbnail = useRef(null);
  useLayoutEffect(() => {
    if (!joined || account?.masked) return;
    const source = document.getElementById("desktop-pane-" + drag.id)?.querySelector("canvas");
    const canvas = thumbnail.current;
    if (!canvas || !source?.width || !source.height) return;
    canvas.height = Math.min(112, Math.round(160 * source.height / source.width));
    canvas.getContext("2d").drawImage(source, 0, 0, canvas.width, canvas.height);
    canvas.hidden = false;
  }, [joined, drag.id, account?.masked]);
  if (!account) return null;
  return createPortal(<div className="desktop-ghost" aria-hidden="true" style={{
    left: Math.min(drag.clientX + 14, window.innerWidth - 200),
    top: Math.min(drag.clientY + 14, window.innerHeight - (joined ? 170 : 48)),
  }}>
    <span>{title(account)}</span>
    {joined && !account.masked && <canvas width={160} ref={thumbnail} hidden />}
  </div>, document.body);
}

function DesktopFrame({ account, model, bounds, background, focused, onFocus, children }) {
  const marker = model?.marker;
  const identified = !background && marker && (!marker.id || marker.id === account.id);
  return <section className={"account-desktop-pane" + (account.id === "default" ? " split-default-pane" : "")}
    style={bounds} hidden={background} id={"desktop-pane-" + account.id}
    data-desktop-id={model && account.id} aria-label={title(account)} data-focused={focused}
    onPointerDownCapture={event => { model?.setMarker(null); onFocus?.(event); }} onFocusCapture={onFocus}>
    {children}
    {identified && <div className="desktop-identify" aria-hidden="true" data-single={!!marker.id}>
      <span><DesktopAccountLabel account={account} /></span>
    </div>}
  </section>;
}

function DesktopPreview({ model, size }) {
  const tr = useTranslation();
  const drop = model.preview;
  if (!drop) return null;
  const { layout } = model;
  const source = layout.panes.find(p => p.id === drop.id);
  const account = source || model.catalog?.instances?.find(item => item.id === drop.id);
  if (!account) return null;
  const next = drop.key && drop.key !== drop.id ? placeDesktop(layout, account, drop) : null;
  const geometry = next && terminalGeometry(next.tree, size.width, size.height);
  const label = { left: tr("向左拆分"), right: tr("向右拆分"), top: tr("向上拆分"), bottom: tr("向下拆分") }[drop.side]
    || (source ? tr("交换位置") : tr("替换画面"));
  return <>
    {source && layout.panes.length > 1 && <div className="desktop-zoom-target" data-target={!!drop.zoom}>
      <Maximize size={15} />{tr("放大到工作区")}
    </div>}
    {drop.zoom && <div className="desktop-preview" style={{ inset: 0 }} data-target="true">
      <span>{title(account)}</span>
    </div>}
    {drop.key === drop.id && <div className="desktop-drag-hint">{tr("继续拖动以调整布局")}</div>}
    {next?.panes.map(pane => {
      const target = pane.id === drop.id;
      return <div className="desktop-preview" data-target={target} key={pane.id}
        style={geometry.panes.get(pane.id)} aria-hidden="true">
        <span>{target ? label + " · " : ""}{title(pane)}</span>
      </div>;
    })}
  </>;
}

// DesktopPane shows one Desktop instance's display. A plugin's desktop
// application uses it too, with its own address and labels.
export function DesktopPane({
  account, isBrowser,
  claudeDesktop = false,
  loneAlt = !claudeDesktop,
  path: instancePath = entry(account.id),
  model, bounds,
  inputLabel = "Claude Desktop 输入",
  ready = true,
  visible,
  background = false,
  paused = false,
  windowVisible = true,
  focused,
  onFocus,
  keyboard,
  systemClipboard = true,
  onStatus,
  onFallback,
  onControl,
}) {
  const tr = useTranslation();
  const box = useRef(null);
  const rfb = useRef(null);
  const input = useRef(null);
  const clipboardRef = useRef(null);
  const clipboardReady = useRef(false);
  const screenVisible = visible && windowVisible;
  const clipboardState = desktopClipboardState({
    ready,
    focused,
    visible,
    windowVisible,
    native: nativeAvailable(),
  });
  const clipboardVisibleRef = useRef(clipboardState.pollingVisible);
  clipboardVisibleRef.current = clipboardState.pollingVisible;
  const current = useRef({ visible: screenVisible && focused, keyboard, systemClipboard, onStatus, onFallback });
  current.current = { visible: screenVisible && focused, keyboard, systemClipboard, onStatus, onFallback };
  const [message, setMessage] = useState("");
  const connecting = message === "正在连接…" || message === "正在连接画面";
  useEffect(() => {
    if (!isBrowser || !focused || !screenVisible) return;
    const command = event => {
      const key = { newTab: "t", closeTab: "w" }[event.detail];
      const client = rfb.current;
      if (!key || !client) return;
      event.preventDefault();
      client.sendKey(0xffe3, "ControlLeft", true);
      client.sendKey(key.charCodeAt(0), "Key" + key.toUpperCase());
      client.sendKey(0xffe3, "ControlLeft", false);
    };
    window.addEventListener("browser-tab-command", command);
    return () => window.removeEventListener("browser-tab-command", command);
  }, [isBrowser, focused, screenVisible]);
  const [sizeError, setSizeError] = useState(false);
  const [connected, setConnected] = useState(false);
  const retain = useDisplayRetention({
    desktop: claudeDesktop && !isBrowser && ready, visible, focused, windowVisible, connected,
  });
  const streamWanted = screenVisible || retain || ((background || paused) && connected);
  const [attempt, retry] = useState(0);
  const failures = useRef(0);
  const frameFallback = useRef(null);
  const sizingRef = useRef(null);
  useEffect(() => {
    if (!focused || !screenVisible) input.current?.deactivate();
    if (rfb.current) {
      rfb.current.viewOnly = !screenVisible;
      rfb.current.cagePaused = !screenVisible;
    }
  }, [focused, screenVisible]);
  useEffect(() => {
    if (focused && screenVisible && connected) {
      const timer = setTimeout(() => {
        if (!workbenchHasFocus()) rfb.current?.focus();
      }, 80);
      return () => clearTimeout(timer);
    }
  }, [focused, screenVisible, connected]);
  useEffect(() => {
    if (!clipboardState.connected) return;
    clipboardReady.current = false;
    const clipboard = shareClipboard({
      connect: () => new WebSocket(runtimeSocketURL(instancePath + "/clipboard")),
      native,
      onStatus: (text) => current.current.onStatus?.(text),
      setActive: (active) => { clipboardReady.current = Boolean(active); },
      isVisible: () => clipboardVisibleRef.current,
    });
    clipboardRef.current = clipboard;
    return () => {
      clipboardReady.current = false;
      clipboardRef.current = null;
      clipboard.dispose();
    };
  }, [account.id, account.generation, clipboardState.connected, instancePath]);
  useEffect(() => {
    clipboardRef.current?.setVisible(clipboardState.pollingVisible);
  }, [clipboardState.pollingVisible]);
  useEffect(() => {
    if (background || !screenVisible) return;
    onControl(account.id, {
      focus: () => rfb.current?.focus(),
      edit: (action) => (input.current?.focused() ? input.current.edit(action) : false),
      pasteText: (text) => Boolean(input.current?.paste(text)),
    });
    return () => onControl(account.id, null);
  }, [account.id, onControl, background, screenVisible]);
  useEffect(() => {
    // Retention only keeps an existing stream. Replacing the instance
    // while hidden must not open its successor until the pane is visible.
    if (!streamWanted || !screenVisible) { setConnected(false); return; }
    const container = box.current;
    if (!container) return;
    let live = true,
      client,
      keys,
      channel,
      sizing,
      clearHandshake,
      reconnectTimer;
    const valid = () => live && current.current.visible;
    setConnected(false);
    setMessage("正在连接…");
    setSizeError(false);
    const path = instancePath;
    const scheduleRetry = (text) => {
      if (!live) return;
      setConnected(false);
      setMessage(text);
      clearTimeout(reconnectTimer);
      reconnectTimer = setTimeout(
        () => retry((v) => v + 1),
        Math.min(1000 * 2 ** failures.current++, 5000),
      );
    };
    const stopSizing = () => {
      sizing?.dispose();
      sizing = undefined;
      sizingRef.current = null;
    };
    const credentials = new AbortController();
    api(path + "/vnc-credentials", undefined, "GET", {}, { signal: credentials.signal })
      .then(({ password, native_input, display_scale, dynamic_scale, browser_wheel_divisor }) => {
        if (!live) return;
        // The local link can request a fresh frame without a WAN round trip.
        // Keep continuous updates and stronger compression for remote links.
        const paceFrames = account.browser_profile && !isRemoteClient();
        const displayKey = accountDisplayKey(account);
        const reuse = paceFrames && !plainDisplays.has(displayKey) && (frameFallback.current?.path !== path ||
          frameFallback.current.generation !== account.generation);
        let drawn = false;
        client = new RFB(container, runtimeSocketURL(path + (reuse ? "/vnc?frames=copy" : "/vnc")), {
          credentials: { password },
          cagePacedUpdates: paceFrames || (claudeDesktop && !isRemoteClient()),
          cageWheelDivisor: () => browser_wheel_divisor || 0,
        });
        clearHandshake = limitDisplayHandshake(client);
        rfb.current = client;
        keys = guestKeys(client.sendKey.bind(client));
        client.sendKey = keys.sendKey;
        client.scaleViewport = true;
        client.background = "var(--paper)";
        // The workbench sizes the display in screen pixels and sets its density;
        // noVNC's own request would use CSS pixels at 96 DPI.
        client.resizeSession = false;
        client.focusOnClick = true;
        client.qualityLevel = 8;
        client.compressionLevel = paceFrames ? 1 : 2;
        client.addEventListener("firstframe", () => {
          if (!live) return;
          drawn = true;
          // The ordinary stream works where frame reuse did not even start.
          if (frameFallback.current?.unsupported) plainDisplays.add(displayKey);
          // A recovery stream only needs to cover this interruption.
          // The next connection should try frame reuse again.
          frameFallback.current = null;
          failures.current = 0;
          setConnected(true);
          setMessage("");
        });
        client.addEventListener("connect", () => {
          if (!live) return;
          setMessage("正在连接画面");
          stopSizing();
          // A session started by an earlier version keeps 96 DPI and reports
          // display_scale 1: its pane is sized in CSS pixels as before.
          sizing = followDisplaySize({
            client, container, desktop: true, density: display_scale ?? 1, follow: dynamic_scale === true,
            resize: (size) => api(path + "/resize", size),
            onError: () => { if (live) setSizeError(true); },
            onSuccess: () => { if (live) setSizeError(false); },
          });
          sizingRef.current = sizing;
          input.current?.dispose();
          channel?.dispose();
          const connection = desktopInputChannel(() => new WebSocket(runtimeSocketURL(path + "/input")));
          channel = connection;
          const request = async (value) => {
            if (value.mode !== "cancel" && !valid()) throw new Error("输入实例已切换，请重新点击输入框");
            const result = await connection.request(value);
            if (value.mode !== "cancel" && !valid()) throw new Error("输入实例已切换，请重新点击输入框");
            return result;
          };
          input.current = installRemoteInput(
            {
              events: client,
              setKeyboardTarget: (target) => client.cageSetKeyboardTarget(target),
              sendKey: (...key) => client.sendKey(...key),
              focus: () => client.focus(),
              pasteText: (text) => client.cagePasteText(text),
              runKeyAction: (action) => client.cageRunInput(action),
            },
            container,
            {
              claudeDesktop,
              loneAlt,
              systemClipboard: () => current.current.systemClipboard,
              clipboardActive: () => clipboardReady.current,
              syncClipboard: async () => {
                const clipboard = clipboardRef.current;
                if (!clipboard || !clipboardReady.current) throw new Error("剪贴板连接尚未就绪");
                await clipboard.sync();
                if (!valid() || clipboard !== clipboardRef.current) throw new Error("粘贴实例已切换");
              },
              caretRect: native_input ? (session) => request({ mode: "status", session }) : undefined,
              insertComposition: native_input
                ? (_id, value) => client.cageRunInput(async () => {
                    const result = await request(value);
                    if (value.mode !== "cancel" && !result.available) {
                      throw new Error("输入位置已失去焦点，请重新点击输入框");
                    }
                    return result;
                  }, value)
                : undefined,
              // Legacy plugin displays can still lack an input relay. Never
              // use their clipboard transport for an account's typed text.
              insertText: native_input || account.browser_profile || account.browser_only
                ? accountTextInput(client, connection.request, committed => live && (committed || current.current.visible))
                : text => client.cagePasteContent(Promise.resolve({ text }), undefined, valid),
              // Browser-only and plugin displays have their own input paths.
              preparePaste: claudeDesktop
                ? () => prepareClipboardPaste("desktop", undefined, { valid, desktop: account.id })
                : undefined,
              pasteContent: (content, prepared) => client.cagePasteContent(
                content,
                (payload) => {
                  if (!valid()) throw new Error("输入目标已切换，请重新传递文件");
                  if (payload.files || payload.fileSelection) {
                    return sendFiles(payload, "desktop", undefined, {
                      valid,
                      desktop: account.id,
                    });
                  }
                  if (!prepared) throw new Error("请从本机复制图片后，在此实例按粘贴快捷键，或以文件方式拖入图片");
                  return sendImage(payload, "desktop", undefined, { prepared });
                },
                valid,
              ),
              inputLabel,
              tabId: () => `desktop:${account.id}`,
              mode: () => current.current.keyboard,
              isActive: valid,
              onStatus: (text) => current.current.onStatus?.(text),
              onFallback: (...args) => current.current.onFallback?.(...args),
            },
          );
          if (valid() && !workbenchHasFocus()) {
            client.focus();
          }
        });
        client.addEventListener("disconnect", () => {
          if (!live) return;
          rfb.current = null;
          // Older displays may lack shared memory or damage notifications.
          // Reuse the normal reconnect path with Xvnc's own encoder.
          if (reuse) frameFallback.current = { path, generation: account.generation, unsupported: !drawn };
          keys?.stop();
          stopSizing();
          input.current?.dispose();
          input.current = null;
          channel?.dispose();
          channel = undefined;
          // Only the way frames are sent failed. Nothing has to recover first.
          if (reuse && !drawn) retry((v) => v + 1);
          else scheduleRetry("画面已断开");
        });
        client.addEventListener("securityfailure", () => {
          scheduleRetry("画面连接校验失败");
        });
      })
      .catch((e) => {
        scheduleRetry(e.message || "画面连接失败");
      });
    return () => {
      live = false;
      credentials.abort();
      clearTimeout(reconnectTimer);
      stopSizing();
      input.current?.dispose();
      input.current = null;
      channel?.dispose();
      keys?.stop();
      clearHandshake?.();
      rfb.current?.disconnect();
      rfb.current = null;
    };
  }, [account.id, account.generation, account.browser_profile, account.browser_only, streamWanted, attempt, instancePath, claudeDesktop, loneAlt]);
  return (
    <DesktopFrame account={account} model={model} bounds={bounds} background={background}
      focused={focused} onFocus={onFocus}>
      <div className="account-desktop-screen" ref={box} />
      {sizeError && !message && (
        <DisplaySizeWarning className="account-desktop-message" onRetry={() => sizingRef.current?.retry()} />
      )}
      {message && (
        <div className="account-desktop-message account-desktop-connection" role="status">
          <RefreshCw className={connecting ? "spin" : ""} aria-hidden="true" />
          <span>{localizeBackendMessage(message, tr)}</span>
          {connecting && <ProgressBar label={localizeBackendMessage(message, tr)} />}
          {/* It keeps its place, so the text above does not move. */}
          <button data-wait={connecting || undefined} style={message === "正在连接…" ? { visibility: "hidden" } : undefined}
            onClick={() => retry(attempt + 1)}>{tr("重新连接")}</button>
        </div>
      )}
    </DesktopFrame>
  );
}

export const accountDisplayKey = item => item.id + ":" + item.generation;

// Displays whose frame reuse never drew anything, by accountDisplayKey. The
// environment may lack what it needs, so later viewers do not try it again.
const plainDisplays = new Set();

// Long enough to work in a terminal and come back.
const hiddenDisplayMs = 5 * 60 * 1000;

// Keep two recent local displays while another view is in front. Their paced
// viewers stop asking for pixels until shown. Continuous streams (remote
// clients and the ordinary browser) retain only a brief round trip.
// Without a key another view, such as a terminal, is in front. The displays
// then age like any hidden one, and are released at once when keep ends.
export function useRecentDisplays(key, keep) {
  const [recent, setRecent] = useState([]);
  const local = key !== "web" && !isRemoteClient();
  useEffect(() => {
    if (!keep) { setRecent([]); return; }
    // Each hidden display owns two canvases and, for local copy frames,
    // two full-resolution capture buffers. Age it from its own last use.
    const now = performance.now();
    setRecent(old => [
      ...(key ? [{ key, expires: Infinity }] : []),
      ...old.filter(item => item.key !== key && item.expires > now)
        .slice(0, local ? 2 : 1)
        .map(item => ({
          key: item.key,
          expires: Math.min(item.expires, now + (local && item.key !== "web" ? hiddenDisplayMs : 5000)),
        })),
    ]);
  }, [key, keep, local]);
  useEffect(() => {
    const next = Math.min(...recent.map(item => item.expires));
    if (next === Infinity) return;
    const timer = setTimeout(() => {
      const now = performance.now();
      setRecent(old => old.filter(item => item.expires > now));
    }, Math.ceil(next - performance.now()));
    return () => clearTimeout(timer);
  }, [recent]);
  return keep ? recent.map(item => item.key).filter(id => id !== key).slice(0, local ? 2 : 1) : [];
}

export const DesktopPanes = forwardRef(function DesktopPanes(
  {
    model,
    ready = true,
    visible,
    windowVisible = true,
    keyboard,
    systemClipboard = true,
    uploads = [],
    status,
    onProjectOpened,
    onStatus,
    onFallback,
    onDetails,
    onJob,
    retainedDisplays = [],
    retainDefault = false,
    paused = false,
    background = false,
    renderDefault,
    defaultControl,
  },
  ref,
) {
  const tr = useTranslation();
  const [closedChooser, setClosedChooser] = useState("");
  const desktopUpdating = Boolean(status?.job?.running && status.job.kind === "claude-desktop-update");
  const controls = useRef(new Map());
  const setControl = useCallback((id, control) => {
    if (control) controls.current.set(id, control);
    else controls.current.delete(id);
  }, []);
  const defaultEntry = model.catalog?.instances?.find((item) => item.id === "default") || { id: "default", label: tr("默认 Desktop") };
  const panes = model.panes.length ? model.panes : [defaultEntry];
  const hasDefaultPane = panes.some((pane) => pane.id === "default");
  const displays = [
    ...(background ? [] : panes),
    ...retainedDisplays,
    ...(retainDefault && (background || !hasDefaultPane) ? [defaultEntry] : []),
  ];
  const { layout, activeID: activePaneID } = model;
  const split = panes.length > 1 && !layout.zoom;
  const { viewport, size } = useSplitSize(model.supportsLayout);
  const geometry = split ? terminalGeometry(layout.tree, size.width, size.height) : null;
  useEffect(() => {
    if (!split || !visible) return;
    document.getElementById("desktop-pane-" + activePaneID)?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [split, activePaneID, visible]);
  useImperativeHandle(
    ref,
    () => ({
      edit: (action) => {
        const target = activePaneID === "default" ? defaultControl?.current : controls.current.get(activePaneID);
        return target?.edit(action) || false;
      },
      pasteText: (text) => pasteActiveDesktopPane({
        activePaneID,
        defaultControl: defaultControl?.current,
        controls: controls.current,
        text,
        onUnavailable: () => onStatus?.(tr("粘贴连接未就绪，请重新连接画面后重试")),
      }),
    }),
    [activePaneID, defaultControl, onStatus, tr],
  );
  const paneIDs = new Set(model.panes.filter((pane) => pane.id !== "default").map((pane) => pane.id));
  const paneUploads = uploads.filter((item) => item.desktop && paneIDs.has(item.desktop));
  const directoryRequest = paneUploads.find((item) => item.directory && item.id !== closedChooser);
  return (
    <div className="account-desktop-shell" hidden={background}>
      {desktopUpdating && !hasDefaultPane && (
        <div className="desktop-progress">
          <DesktopProgress job={status.job} onDetails={onDetails} />
        </div>
      )}
      <div className="account-desktop-panes desktop-viewport" ref={viewport}>
        {!nativeAvailable() && <BrowserUploads requests={paneUploads} onStatus={onStatus} />}
        {directoryRequest && status && (
          <ProjectDialog
            key={directoryRequest.id}
            status={status}
            activate={false}
            onClose={() => {
              setClosedChooser(directoryRequest.id);
              void api("/input/files/cancel", {
                target: "desktop",
                id: directoryRequest.id,
                desktop: directoryRequest.desktop,
              }).catch((e) => onStatus?.(e.message));
            }}
            onOpened={async (workspace) => {
              await api("/input/files/directory", {
                target: "desktop",
                id: directoryRequest.id,
                desktop: directoryRequest.desktop,
                workspace,
              });
              setClosedChooser(directoryRequest.id);
              await onProjectOpened?.(workspace);
            }}
          />
        )}
        <div className="desktop-canvas" data-split={split} style={geometry && {
          minWidth: geometry.minimum.width, minHeight: geometry.minimum.height,
        }}>
          {displays.map((a) => {
            const retained = a.id === "default" ? !hasDefaultPane : retainedDisplays.includes(a);
            const hidden = background || retained || Boolean(layout.zoom && a.id !== activePaneID);
            const frame = {
              account: a, model, background: hidden, bounds: geometry?.panes.get(a.id),
              focused: !hidden && activePaneID === a.id,
              onFocus: () => model.focusPane(a.id),
            };
            if (a.id === "default") {
              return <DesktopFrame key={a.id} {...frame}>{renderDefault?.(frame.focused, hidden)}</DesktopFrame>;
            }
            if (a.id === model.installID && !hidden) {
              return <ClaudeDesktop key={a.id} status={status} visible={visible} autoStart={false}
                onDetails={onDetails} onStatus={onStatus} onJob={onJob} startAccount={() => model.act(a, "start")} />;
            }
            return <DesktopPane
              key={a.browser_profile ? accountDisplayKey(a) : a.id}
              {...frame}
              paused={paused}
              isBrowser={model.isBrowser(a)}
              claudeDesktop={!a.browser_only}
              ready={ready && !(desktopUpdating && !a.browser_only)}
              visible={visible && !hidden}
              windowVisible={windowVisible}
              keyboard={keyboard}
              systemClipboard={systemClipboard}
              onStatus={onStatus}
              onFallback={onFallback}
              onControl={setControl}
            />;
          })}
          {geometry?.dividers.map(divider => <SplitDivider key={"divider-" + divider.id} divider={divider}
            onResize={model.resize} label="Claude Desktop" />)}
          <DesktopPreview model={model} size={size} />
        </div>
      </div>
    </div>
  );
});
