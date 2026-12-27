// How CPU and memory use look in live tables.
export const percent = (n) => (n >= 99.95 ? "100%" : n < 0.05 ? "0%" : `${n.toFixed(1)}%`);
export function memory(n) {
  let unit = 0;
  while (n >= 1023.5 && unit < 4) { n /= 1024; unit++; }
  return `${unit > 1 && n < 9.95 ? n.toFixed(1) : Math.round(n)} ${["B", "KB", "MB", "GB", "TB"][unit]}`;
}
export const shownCPU = (n) => Math.round(n * 10); // so rows that look equal don’t trade places
export const heat = (share) => Math.min(38, Math.sqrt(Math.max(0, share)) * 5);
