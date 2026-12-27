// A draggable divider in front of a panel at the right ("x") or bottom ("y").
export function split(handle, panel, { axis, min, reserve }) {
  const [at, start, end, dim, inner, less, more] = axis === "x"
    ? ["clientX", "left", "right", "width", () => panel.parentElement.clientWidth, "ArrowRight", "ArrowLeft"]
    : ["clientY", "top", "bottom", "height", () => innerHeight, "ArrowDown", "ArrowUp"];
  const set = (px) => {
    const max = Math.max(min, inner() - reserve); // what must stay visible beside the panel
    px = Math.max(min, Math.min(max, px));
    panel.style[dim] = `${px}px`;
    handle.setAttribute("aria-valuemin", min);
    handle.setAttribute("aria-valuemax", Math.round(max));
    handle.setAttribute("aria-valuenow", Math.round(px));
  };
  let offset = null;
  handle.addEventListener("pointerdown", (e) => {
    if (e.button) return;
    e.preventDefault();
    handle.setPointerCapture(e.pointerId);
    offset = e[at] - panel.getBoundingClientRect()[start]; // keep the grab point under the pointer
    handle.classList.add("dragging");
  });
  handle.addEventListener("pointermove", (e) => {
    if (offset !== null) set(panel.getBoundingClientRect()[end] - e[at] + offset);
  });
  handle.addEventListener("lostpointercapture", () => { offset = null; handle.classList.remove("dragging"); });
  handle.addEventListener("keydown", (e) => {
    const d = { [more]: 24, [less]: -24 }[e.key];
    if (d) { e.preventDefault(); set(panel.getBoundingClientRect()[dim] + d); }
  });
  addEventListener("resize", () => { if (panel.style[dim]) set(parseFloat(panel.style[dim])); });
}
