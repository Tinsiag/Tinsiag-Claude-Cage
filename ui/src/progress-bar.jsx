import React from "react";
import { hasDesktopSteps, progressPercent } from "./job-progress.mjs";
import { useDesktopPercent } from "./use-desktop-percent";
import "./progress-bar.css";

function Bar({ percent, label, decorative }) {
  const known = percent !== null;
  const shown = known ? Math.floor(percent) : undefined;
  return (
    <span className="job-progress" aria-hidden={decorative || undefined}>
      <span className={known ? "job-meter" : "job-meter job-meter-active"}
        {...(!decorative && { role: "progressbar", "aria-label": label, "aria-valuemin": 0, "aria-valuemax": 100, "aria-valuenow": shown })}>
        <span style={known ? { width: `${percent}%` } : undefined} />
      </span>
      {known && <span className="job-progress-percent" aria-hidden="true">{shown}%</span>}
    </span>
  );
}

function DesktopBar({ job, ...props }) {
  return <Bar {...props} percent={useDesktopPercent(job)} />;
}

// The progress of an operation, next to the text that names it. It takes the
// controller's job, or done and total of work the page counts itself. Without
// either it only shows that the operation goes on. A decorative bar repeats
// one that assistive technology already reads elsewhere.
export function ProgressBar({ job, done, total, label, decorative }) {
  if (hasDesktopSteps(job)) return <DesktopBar key={job.id} job={job} label={label} decorative={decorative} />;
  return <Bar key={job?.id} percent={progressPercent({ job, done, total })} label={label} decorative={decorative} />;
}
