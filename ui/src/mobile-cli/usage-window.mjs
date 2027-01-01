// Plan limits as the phone shows them. Times are in seconds.
const oldAfter = 15 * 60;

export function usageWindow(window, now) {
  if (!Number.isFinite(window?.used_percentage)) return null;
  const reset = window.resets_at || 0, seen = window.observed_at || 0;
  if (reset && reset <= now) return { expired: true };
  const percent = Math.round(window.used_percentage * 10) / 10;
  return { percent, reset, seen, old: !seen || now - seen > oldAfter, level: percent >= 95 ? "full" : percent >= 80 ? "high" : "" };
}

// A check on the computer takes a few seconds, so ask again soon, but not forever.
export const usageDelay = checks => checks > 0 && checks <= 5 ? 4000 : 60000;

export function usageTime(seconds, now, locale) {
  const date = new Date(seconds * 1000);
  const today = date.toDateString() === new Date(now * 1000).toDateString();
  return new Intl.DateTimeFormat(locale, { ...(today ? {} : { month: "numeric", day: "numeric" }), hour: "2-digit", minute: "2-digit", hourCycle: "h23" }).format(date);
}
