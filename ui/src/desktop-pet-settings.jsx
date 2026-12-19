import React, { useCallback, useEffect, useState } from "react";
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
        {pets.length > 0 && (
          <div className="appearance-row">
            <div>
              <span>{tr("屏幕四周氛围光")}</span>
            </div>
            <div className="appearance-control">
              <label className="appearance-switch">
                <input
                  type="checkbox"
                  role="switch"
                  aria-label={tr("屏幕四周氛围光")}
                  checked={Boolean(state.ambient)}
                  disabled={busy}
                  onChange={(e) => void run("set", { ambient: e.target.checked })}
                />
              </label>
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
      {error && <div className="error-message" role="alert">{error}</div>}
    </>
  );
}
