import React, { useEffect, useState } from "react";
import { localizeBackendMessage } from "./backend-message.mjs";
import { advanceProgress } from "./claude-desktop-job.mjs";
import { useTranslation } from "./interface-language.mjs";
import "./setup-progress.css";
import "./claude-desktop.css";

function stepLabel(step, tr) {
  switch (step) {
    case "dependencies-download":
    case "dependencies-install": return tr("正在准备安装依赖…");
    case "source": return tr("正在验证安装源…");
    case "download": return tr("正在下载 {0}…", "Claude Desktop");
    case "install": return tr("正在安装 {0}…", "Claude Desktop");
  }
  return "";
}

export function DesktopProgress({ job, onDetails }) {
  const tr = useTranslation();
  const [progress, setProgress] = useState(() => advanceProgress(null, job, Date.now()));
  useEffect(() => {
    const advance = () => setProgress((previous) => advanceProgress(previous, job, Date.now()));
    advance();
    if (!job.running) return;
    const timer = setInterval(advance, 250);
    return () => clearInterval(timer);
  }, [job]);
  const percent = Math.floor(progress.percent);
  const label = stepLabel(job.step?.name, tr) || localizeBackendMessage(job.message, tr);
  return (
    <div className="desktop-job">
      <span className="desktop-job-label" role="status">{label}</span>
      <span className="desktop-job-percent" aria-hidden="true">{percent}%</span>
      <div className="setup-meter" role="progressbar" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={percent}>
        <span style={{ width: `${progress.percent}%` }} />
      </div>
      {onDetails && <button type="button" className="text-button" onClick={onDetails}>{tr("操作详情")}</button>}
    </div>
  );
}
