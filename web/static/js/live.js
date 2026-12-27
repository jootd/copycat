// Repeats a load while its view is on screen, one request at a time.
export function poll(load, every) {
  let on = false, timer = 0, running = false, again = false;
  async function tick() {
    clearTimeout(timer);
    if (!on || document.hidden) return;
    if (running) { again = true; return; }
    running = true;
    await load();
    running = false;
    clearTimeout(timer);
    timer = setTimeout(tick, again ? 0 : every);
    again = false;
  }
  document.addEventListener("visibilitychange", tick);
  return {
    start() { on = true; tick(); },
    stop() { on = false; clearTimeout(timer); },
    soon(ms) { setTimeout(tick, ms); },
  };
}
