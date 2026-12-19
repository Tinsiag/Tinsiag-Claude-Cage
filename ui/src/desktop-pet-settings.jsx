import React, { useCallback, useEffect, useRef, useState } from "react";
import { LoaderCircle, Upload } from "lucide-react";
import { InlineSelect } from "./inline-select";
import { native } from "./api";
import { useTranslation } from "./interface-language.mjs";

// The desktop pet switch, like Codex's: Windows shows an imported Codex pet on
// the desktop; while Claude controls the computer it reports progress beside it.
const sizes = [72, 96, 128, 160];

export function DesktopPetSettings() {
  const tr = useTranslation();
  const [state, setState] = useState(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const run = useCallback(async (operation, extra = {}) => {
    setBusy(true);
    setError("");
    try {
      setState(await native("companion", { operation, ...extra }));
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy(false);
    }
  }, []);

  useEffect(() => {
    void run("status");
    // The tray menu and the pet's own menu can switch it too.
    const changed = () => void run("status");
    window.addEventListener("cage-companion-changed", changed);
    return () => window.removeEventListener("cage-companion-changed", changed);
  }, [run]);

  if (!state && !error) return null;
  const pets = state?.pets ?? [];
  return (
    <>
      <h4>{tr("桌宠")}</h4>
      <div className="settings-card">
        <div className="appearance-row">
          <div>
            <span>{tr("显示桌宠")}</span>
            <p>{tr("让桌宠常驻桌面。Claude 操控电脑时，它会显示实时进度，屏幕四周亮起氛围光。")}</p>
          </div>
          <div className="appearance-control">
            <label className="appearance-switch">
              <input
                type="checkbox"
                role="switch"
                aria-label={tr("显示桌宠")}
                checked={Boolean(state?.enabled)}
                disabled={busy || !state}
                onChange={(e) => void run("set", { enabled: e.target.checked })}
              />
            </label>
          </div>
        </div>
        {pets.length > 0 && (
          <div className="appearance-row">
            <div>
              <span>{tr("当前桌宠")}</span>
            </div>
            <div className="appearance-control">
              <InlineSelect
                aria-label={tr("当前桌宠")}
                value={state.petId ?? pets[0].id}
                disabled={busy}
                onValueChange={(petId) => void run("set", { petId })}
              >
                {pets.map((pet) => (
                  <option key={pet.id} value={pet.id}>{pet.name}</option>
                ))}
              </InlineSelect>
              <button type="button" disabled={busy} onClick={() => void run("remove", { petId: state.petId ?? pets[0].id })}>
                {tr("移除桌宠")}
              </button>
            </div>
          </div>
        )}
        {pets.length > 0 && (
          <div className="appearance-row">
            <div>
              <span>{tr("桌宠大小")}</span>
            </div>
            <div className="appearance-control">
              <InlineSelect
                aria-label={tr("桌宠大小")}
                value={String(sizes.includes(state.width) ? state.width : 96)}
                disabled={busy}
                onValueChange={(width) => void run("set", { width: Number(width) })}
              >
                {sizes.map((size) => (
                  <option key={size} value={String(size)}>{`${size} px`}</option>
                ))}
              </InlineSelect>
            </div>
          </div>
        )}
        <div className="appearance-row appearance-import">
          <div>
            <span>{tr("导入 Codex 桌宠…")}</span>
          </div>
          <div className="appearance-control">
            <button type="button" disabled={busy} onClick={() => void run("import")}>
              {busy ? <LoaderCircle size={15} className="spin" /> : <Upload size={15} />}
              {tr("导入 Codex 桌宠…")}
            </button>
          </div>
        </div>
      </div>
      {state && "pointer" in state && <DesktopControlVisuals state={state} run={run} tr={tr} />}
      {error && <div className="error-message" role="alert">{error}</div>}
    </>
  );
}

const flowPeriods = [["20", "慢"], ["12", "正常"], ["6", "快"]];
const breathePeriods = [["7", "慢"], ["4", "正常"], ["2", "快"]];
const nearest = (choices, value) =>
  choices.reduce((best, [v]) => (Math.abs(v - value) < Math.abs(best - value) ? v : best), choices[0][0]);

// How Claude's control of the computer shows on the screen. Independent of the
// pet: each part has its own switch, and a change applies and shows at once.
function DesktopControlVisuals({ state, run, tr }) {
  const set = (name, value) => void run("set", { [name]: value });
  const row = (label, control, note) => (
    <div className="appearance-row" key={label}>
      <div>
        <span>{tr(label)}</span>
        {note && <p>{tr(note)}</p>}
      </div>
      <div className="appearance-control">{control}</div>
    </div>
  );
  const toggle = (label, name, note) =>
    row(label, (
      <label className="appearance-switch">
        <input type="checkbox" role="switch" aria-label={tr(label)} checked={Boolean(state[name])} onChange={(e) => set(name, e.target.checked)} />
      </label>
    ), note);
  const choose = (label, name, choices, value = state[name], convert = (v) => v) =>
    row(label, (
      <InlineSelect aria-label={tr(label)} value={String(value)} onValueChange={(v) => set(name, convert(v))}>
        {choices.map(([v, text]) => <option key={v} value={v}>{tr(text)}</option>)}
      </InlineSelect>
    ));
  const slide = (label, name, min, max, unit = "px", step = 1) =>
    row(label, <Slider label={tr(label)} value={state[name]} min={min} max={max} step={step} unit={unit} onCommit={(v) => set(name, v)} />);
  return (
    <>
      <h4>{tr("桌面控制可视化")}</h4>
      <div className="settings-card">
        {toggle("屏幕四周氛围光", "ambient", "Claude 操控电脑时，显示它正在操作哪里。关闭桌宠后仍可使用。")}
        {state.ambient && (
          <>
            {choose("氛围光强度", "ambientStrength", [["gentle", "轻柔"], ["standard", "标准"], ["vivid", "醒目"]])}
            {slide("光带宽度", "ambientWidth", 8, 60)}
            {slide("边缘亮线宽度", "ambientLine", 1, 8, "px", 0.5)}
            {slide("氛围光亮度", "ambientBrightness", 0.3, 1.6, "%", 0.05)}
            {choose("流动速度", "flowSeconds", flowPeriods, nearest(flowPeriods, state.flowSeconds), Number)}
            {choose("呼吸节奏", "breatheSeconds", breathePeriods, nearest(breathePeriods, state.breatheSeconds), Number)}
            {choose("氛围光颜色", "ambientTheme", [["state", "跟随操作状态"], ["blue", "蓝色"], ["lavender", "薰衣草紫"], ["aqua", "青色"]])}
            {choose("显示范围", "ambientDisplays", [["controlled", "正在操作的显示器"], ["primary", "主显示器"], ["all", "所有显示器"]])}
            {row("预览", <button type="button" onClick={() => void run("previewAmbient", { mode: "pointer" })}>{tr("预览")}</button>)}
          </>
        )}
      </div>
      <div className="settings-card">
        {toggle("显示 Claude 的鼠标", "pointer")}
        {state.pointer && (
          <>
            {toggle("名称标签", "pointerLabel")}
            {toggle("移动轨迹", "pointerTrail")}
            {toggle("点击波纹", "pointerRipple")}
            {toggle("拖动轨迹", "pointerDrag")}
            {toggle("滚动提示", "pointerScroll")}
            {slide("鼠标大小", "pointerSize", 18, 56)}
            {slide("鼠标不透明度", "pointerOpacity", 0.4, 1, "%", 0.05)}
            {choose("鼠标颜色", "pointerColor", [["violet", "蓝紫色"], ["blue", "蓝色"], ["aqua", "青色"], ["coral", "珊瑚色"]])}
            {row("预览", <button type="button" onClick={() => void run("previewPointer")}>{tr("预览")}</button>)}
          </>
        )}
      </div>
      <div className="settings-card">
        {row("恢复默认设置", <button type="button" onClick={() => void run("resetVisuals")}>{tr("恢复默认设置")}</button>)}
      </div>
    </>
  );
}

// Shows the value while it is dragged, and passes it on a few times a second.
function Slider({ label, value, min, max, step, unit, onCommit }) {
  const [draft, setDraft] = useState(null);
  const timer = useRef(null);
  useEffect(() => () => clearTimeout(timer.current), []);
  // The saved value has caught up with the last one chosen.
  useEffect(() => { if (!timer.current) setDraft(null); }, [value]);
  const shown = draft ?? value;
  return (
    <>
      <input type="range" aria-label={label} min={min} max={max} step={step} value={shown}
        onChange={(e) => {
          const next = Number(e.target.value);
          setDraft(next);
          clearTimeout(timer.current);
          timer.current = setTimeout(() => { timer.current = null; onCommit(next); }, 120);
        }} />
      <output>{unit === "%" ? `${Math.round(shown * 100)}%` : `${shown} ${unit}`}</output>
    </>
  );
}
