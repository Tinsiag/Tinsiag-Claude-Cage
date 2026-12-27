import React, { useEffect, useRef, useState } from "react";
import { ArrowUp, ArrowDown } from "lucide-react";
import { api } from "./api";
import { useTranslation } from "./interface-language.mjs";

function speedLabel(value) {
  if (value == null) return "—";
  if (value < 1024) return `${Math.round(value)} B/s`;
  if (value < 1024 ** 2) return `${(value / 1024).toFixed(1)} KiB/s`;
  if (value < 1024 ** 3) return `${(value / 1024 ** 2).toFixed(1)} MiB/s`;
  return `${(value / 1024 ** 3).toFixed(1)} GiB/s`;
}

export function NetworkSpeed({ enabled }) {
  const tr = useTranslation();
  const element = useRef(null);
  const [visible, setVisible] = useState(false);
  const [rates, setRates] = useState(null);
  // Follow the actual container query, including sidebar and font size changes.
  useEffect(() => {
    const observer = new ResizeObserver(([entry]) => setVisible(entry.contentRect.width > 0));
    observer.observe(element.current);
    return () => observer.disconnect();
  }, []);
  useEffect(() => {
    if (!enabled || !visible) {
      setRates(null);
      return;
    }
    const controller = new AbortController();
    let previous = null, timer;
    const measure = async () => {
      const start = performance.now();
      try {
        const result = await api("/proxy/connections?speed=1", undefined, undefined, {}, {
          signal: controller.signal,
        });
        if (controller.signal.aborted) return;
        if (Object.hasOwn(result, "up")) {
          setRates(Number.isFinite(result.up) && Number.isFinite(result.down) ? result : null);
          return;
        }
        // Older controllers ignore the query and return cumulative counters.
        const current = {
          up: result.uploadTotal,
          down: result.downloadTotal,
          time: performance.now(),
        };
        if (![current.up, current.down].every(value => Number.isFinite(value) && value >= 0)) {
          throw new Error("流量数据不可用");
        }
        // A restarted core or an unavailable core can reset the counters.
        // Collect a fresh baseline before calculating another rate.
        if (previous && (current.up < previous.up || current.down < previous.down)) {
          previous = null;
          setRates(null);
        } else {
          const seconds = previous && (current.time - previous.time) / 1000;
          setRates(seconds > 0 ? {
            up: (current.up - previous.up) / seconds,
            down: (current.down - previous.down) / seconds,
          } : null);
          previous = current;
        }
      } catch {
        if (controller.signal.aborted) return;
        previous = null;
        setRates(null);
      } finally {
        // The core already waits for its next one-second sample.
        if (!controller.signal.aborted) timer = setTimeout(measure, Math.max(0, 1000 - (performance.now() - start)));
      }
    };
    measure();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [enabled, visible]);

  return (
    <span ref={element} className="status-network-speed" role="group" aria-label={tr("代理实时速度")}>
      <span>
        <ArrowUp size={12} role="img" aria-label={tr("上行速度")} tabIndex={0} />
        <span>{speedLabel(enabled ? rates?.up : null)}</span>
      </span>
      <span>
        <ArrowDown size={12} role="img" aria-label={tr("下行速度")} tabIndex={0} />
        <span>{speedLabel(enabled ? rates?.down : null)}</span>
      </span>
    </span>
  );
}
