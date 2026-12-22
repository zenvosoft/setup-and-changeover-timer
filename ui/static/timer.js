"use strict";
// Keeps the clocks of the page running between two refreshes. An element with
// data-running holds a time such as 4:07 and counts on from it, so the clock of
// the browser does not have to be right. data-target, in seconds or in units of
// data-unit seconds, marks the element when it is exceeded.
(() => {
  const pad = (n) => String(n).padStart(2, "0");
  const format = (total) => {
    const h = Math.floor(total / 3600);
    const m = Math.floor(total / 60) % 60;
    const s = total % 60;
    return h ? h + ":" + pad(m) + ":" + pad(s) : m + ":" + pad(s);
  };
  const parse = (text) => text.trim().split(":").reduce((sum, part) => sum * 60 + Number(part), 0);
  const offsets = new WeakMap();
  const tick = () => {
    document.querySelectorAll("[data-running]").forEach((element) => {
      if (!offsets.has(element)) {
        offsets.set(element, Date.now() - parse(element.textContent) * 1000);
      }
      const passed = Math.max(0, Math.floor((Date.now() - offsets.get(element)) / 1000));
      element.textContent = format(passed);
      const target = Number(element.dataset.target || 0) * Number(element.dataset.unit || 1);
      element.classList.toggle("over", target > 0 && passed > target);
    });
  };
  tick();
  setInterval(tick, 500);
})();
