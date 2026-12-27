import { useEffect, useState } from "react";
import { advanceProgress } from "./claude-desktop-job.mjs";

// The position of a Claude Desktop job, which also moves between two reads of
// the status.
export function useDesktopPercent(job) {
  const [progress, setProgress] = useState(() => advanceProgress(null, job, Date.now()));
  useEffect(() => {
    const advance = () => setProgress((previous) => advanceProgress(previous, job, Date.now()));
    advance();
    if (!job.running) return;
    const timer = setInterval(advance, 250);
    return () => clearInterval(timer);
  }, [job]);
  return progress.percent;
}
