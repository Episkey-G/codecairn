// 关系图谱：画布上的力导向图。没有第三方库；位置和缩放按 key 记着，数据刷新后图不会跳。
(() => {
"use strict";
const MEM = {}; // key → {pos: {id: {x, y}}, view: {k, x, y}}
const still = matchMedia("(prefers-reduced-motion:reduce)");

// canvas 不认 CSS 变量和 light-dark()，借一个元素换成实际颜色
function palette(box) {
  const p = document.createElement("i"); p.style.display = "none"; box.append(p);
  const c = {}; for (const k of ["ink", "ink2", "mute", "line2", "acc", "bad", "warn", "bg"]) { p.style.color = `var(--${k})`; c[k] = getComputedStyle(p).color; }
  p.remove(); return c;
}

function tick(N, E, a, groups, local) {
  for (let i = 0; i < N.length; i++) for (let j = i + 1; j < N.length; j++) {
    const p = N[i], q = N[j]; let dx = q.x - p.x, dy = q.y - p.y, d2 = dx * dx + dy * dy;
    if (d2 > 160000) continue;
    if (d2 < 1) { dx = (i % 7) - 3 || 1; dy = (j % 5) - 2 || 1; d2 = dx * dx + dy * dy; }
    const f = 900 * a / d2; p.vx -= dx * f; p.vy -= dy * f; q.vx += dx * f; q.vy += dy * f;
  }
  for (const e of E) {
    const dx = e.t.x - e.s.x, dy = e.t.y - e.s.y, d = Math.hypot(dx, dy) || 1, f = (d - (e.weak && !local ? 110 : local ? 95 : 70)) / d * a * (e.weak && !local ? .03 : .16);
    e.s.vx += dx * f; e.s.vy += dy * f; e.t.vx -= dx * f; e.t.vy -= dy * f;
  }
  for (const n of N) {
    const g = groups[n.group] || {x: 0, y: 0};
    n.vx += (g.x - n.x) * .035 * a; n.vy += (g.y - n.y) * .035 * a;
    if (!n.fix) { n.x += Math.max(-24, Math.min(24, n.vx)); n.y += Math.max(-24, Math.min(24, n.vy)); }
    n.vx *= .6; n.vy *= .6;
  }
}

// data = {nodes: [{id, label, color, group, focus, bad}], edges: [{s, t, weak}]}；opt = {key, open(id, ev), small, hit(id)}
function mount(box, data, opt) {
  const mem = MEM[opt.key] = MEM[opt.key] || {pos: {}, view: null};
  const cv = document.createElement("canvas"); box.replaceChildren(cv);
  const cx = cv.getContext("2d"), by = {}, names = [...new Set(data.nodes.map(n => n.group))].sort();
  const R = names.length > 1 ? 90 + 26 * Math.sqrt(data.nodes.length) : 0, groups = {};
  names.forEach((g, i) => { const a = i / names.length * Math.PI * 2 - Math.PI; groups[g] = {x: Math.cos(a) * R, y: Math.sin(a) * R * .7}; });
  let fresh = 0;
  const N = data.nodes.map((n, i) => {
    const p = mem.pos[n.id], g = groups[n.group], r = 14 * Math.sqrt(i + 1), a = i * 2.4; if (!p) fresh++;
    return by[n.id] = {...n, x: p ? p.x : g.x + Math.cos(a) * r, y: p ? p.y : g.y + Math.sin(a) * r, vx: 0, vy: 0, deg: 0, near: new Set()};
  });
  const E = data.edges.filter(e => by[e.s] && by[e.t]).map(e => ({s: by[e.s], t: by[e.t], weak: e.weak}));
  E.forEach(e => { e.s.near.add(e.t.id); e.t.near.add(e.s.id); if (!e.weak) { e.s.deg++; e.t.deg++; } });
  N.forEach(n => n.r = (opt.small ? 3.5 : 4) + Math.min(7, Math.sqrt(n.deg) * 1.7) + (n.focus ? 2 : 0));
  const local = N.find(n => n.focus); if (local) local.x = local.y = 0;
  // 先在内存里算好再画，打开时不会晃；拖动节点时才继续动
  if (fresh || opt.relayout) { const steps = fresh === N.length ? 320 : 120; for (let i = 0; i < steps; i++) tick(N, E, 1 - i / steps, groups, local); }
  const save = () => N.forEach(n => mem.pos[n.id] = {x: n.x, y: n.y}); save();

  let W = 0, H = 0, C = palette(box), hover = null, drag = null, heat = 0, raf = 0, v = mem.view;
  const lbl = n => opt.small && n.label.length > 13 ? n.label.slice(0, 12) + "…" : n.label.length > 24 ? n.label.slice(0, 23) + "…" : n.label;
  function fit() {
    if (!N.length) return {k: 1, x: W / 2, y: H / 2};
    const xs = N.map(n => n.x), ys = N.map(n => n.y), x0 = Math.min(...xs), x1 = Math.max(...xs), y0 = Math.min(...ys), y1 = Math.max(...ys);
    const px = opt.small ? 44 : 90, py = opt.small ? 26 : 60, w = W - (opt.padRight || 0), k = Math.max(!opt.small && W < 600 ? .5 : .15, Math.min(opt.small ? 1.1 : 1.6, (w - px * 2) / Math.max(x1 - x0, 1), (H - py * 2) / Math.max(y1 - y0, 1)));
    return {k, x: w / 2 - (x0 + x1) / 2 * k, y: H / 2 - (y0 + y1) / 2 * k};
  }
  function draw() {
    raf = 0;
    if (!cv.isConnected || !W) return;
    if (heat > .02) { tick(N, E, heat, groups, local); heat *= .97; save(); queue(); }
    const dpr = devicePixelRatio || 1; cx.setTransform(dpr, 0, 0, dpr, 0, 0); cx.clearRect(0, 0, W, H);
    const X = n => n.x * v.k + v.x, Y = n => n.y * v.k + v.y, hot = hover && by[hover], off = n => (hot && n !== hot && !hot.near.has(n.id)) || (opt.hit && !opt.hit(n.id));
    for (const e of E) {
      const on = hot && (e.s === hot || e.t === hot);
      cx.globalAlpha = on ? .95 : hot || (opt.hit && (off(e.s) || off(e.t))) ? .12 : e.weak ? .55 : .9; cx.strokeStyle = on ? C.acc : e.weak ? C.mute : C.line2; cx.lineWidth = on ? 1.4 : 1;
      cx.setLineDash(e.weak ? [3, 4] : []); cx.beginPath(); cx.moveTo(X(e.s), Y(e.s)); cx.lineTo(X(e.t), Y(e.t)); cx.stroke();
    }
    cx.setLineDash([]);
    const z = Math.max(.75, Math.min(1.5, Math.sqrt(v.k)));
    for (const n of N) {
      cx.globalAlpha = off(n) ? .18 : 1; cx.fillStyle = n.color; cx.beginPath(); cx.arc(X(n), Y(n), n.r * z, 0, 7); cx.fill();
      if (n.focus || n === hot) { cx.strokeStyle = C.ink; cx.lineWidth = 1.5; cx.beginPath(); cx.arc(X(n), Y(n), n.r * z + 3, 0, 7); cx.stroke(); }
      else if (n.bad) { cx.strokeStyle = C.bad; cx.lineWidth = 1.5; cx.beginPath(); cx.arc(X(n), Y(n), n.r * z + 2.5, 0, 7); cx.stroke(); }
    }
    // 名字按重要程度依次放，和已放的重叠就不画；放大后会露出更多
    cx.font = `${opt.small ? 11 : 12}px -apple-system,BlinkMacSystemFont,"PingFang SC","Microsoft YaHei",sans-serif`; cx.textAlign = "center"; cx.textBaseline = "top";
    // 节点本身也算占位，名字不压在别的节点上；小图里节点多时只写几个主要的
    const used = N.map(n => [X(n) - n.r * z - 1, Y(n) - n.r * z - 1, X(n) + n.r * z + 1, Y(n) + n.r * z + 1]), few = opt.small && N.length > 16, names = [], hits = (a, u) => a[0] < u[2] && a[2] > u[0] && a[1] < u[3] && a[3] > u[1]; let left = few ? 6 : 1e9;
    const rank = n => (n === hot ? 1e6 : 0) + (n.focus ? 1e5 : 0) + (hot && hot.near.has(n.id) ? 1e4 : 0) + n.deg;
    for (const n of [...N].sort((a, b) => rank(b) - rank(a))) {
      if (off(n) || (left <= 0 && n !== hot && !(hot && hot.near.has(n.id)))) continue;
      const s = lbl(n), w = cx.measureText(s).width, r = n.r * z, x0 = X(n), y0 = Y(n), mid = Math.max(w / 2 + 4, Math.min(W - w / 2 - 4, x0));
      if (x0 < 0 || x0 > W || y0 < 0 || y0 > H) continue;
      // 依次试节点的下、上、右、左
      const spot = [[mid, y0 + r + 5], [mid, y0 - r - 18], [x0 + r + 7 + w / 2, y0 - 6], [x0 - r - 7 - w / 2, y0 - 6]].map(([x, y]) => [x - w / 2 - 3, y - 1, x + w / 2 + 3, y + 14]).find((b, i) => (n === hot && !i) || b[0] >= 0 && b[2] <= W && !used.some(u => hits(b, u)));
      // 小图只写几个主要的，允许压到别的节点，不然连线最多的中心节点反而没有名字
      const b = spot || (few && [mid - w / 2 - 3, y0 + r + 4, mid + w / 2 + 3, y0 + r + 19]); if (!b || (!spot && names.some(u => hits(b, u)))) continue;
      left--; names.push(b);
      const x = (b[0] + b[2]) / 2, y = b[1] + 1;
      used.push(b); cx.globalAlpha = 1; cx.fillStyle = n === hot || n.focus ? C.ink : C.ink2;
      cx.strokeStyle = C.bg; cx.lineWidth = 3; cx.lineJoin = "round"; cx.strokeText(s, x, y); cx.fillText(s, x, y);
    }
    cx.globalAlpha = 1;
  }
  const queue = () => { if (!raf) raf = requestAnimationFrame(draw); };
  const at = ev => { const b = cv.getBoundingClientRect(); return [ev.clientX - b.left, ev.clientY - b.top]; };
  const pick = (x, y) => { if (!v) return null; let best = null, bd = 14; for (const n of N) { const d = Math.hypot(n.x * v.k + v.x - x, n.y * v.k + v.y - y) - n.r; if (d < bd) { bd = d; best = n; } } return best; };
  const setV = nv => { v = nv; mem.view = nv; };
  const zoom = (f, x = W / 2, y = H / 2) => { if (!v) return; const k = Math.max(.15, Math.min(5, v.k * f)); setV({k, x: x - (x - v.x) * k / v.k, y: y - (y - v.y) * k / v.k}); queue(); };
  cv.addEventListener("pointerdown", ev => { const [x, y] = at(ev); cv.setPointerCapture(ev.pointerId); drag = {n: pick(x, y), x, y, vx: v.x, vy: v.y, moved: false}; if (drag.n) drag.n.fix = true; });
  cv.addEventListener("pointermove", ev => {
    const [x, y] = at(ev);
    if (!drag) { const n = pick(x, y), id = n ? n.id : null; if (id !== hover) { hover = id; cv.style.cursor = id ? "pointer" : "grab"; queue(); } return; }
    if (Math.hypot(x - drag.x, y - drag.y) > 4) drag.moved = true;
    if (!drag.moved) return;
    if (drag.n) { drag.n.x = (x - v.x) / v.k; drag.n.y = (y - v.y) / v.k; heat = still.matches ? 0 : .35; save(); }
    else if (v) setV({k: v.k, x: drag.vx + x - drag.x, y: drag.vy + y - drag.y});
    queue();
  });
  const up = ev => { if (!drag) return; const d = drag; drag = null; if (d.n) { d.n.fix = false; if (!d.moved && ev.type === "pointerup") opt.open(d.n.id, ev); } };
  cv.addEventListener("pointerup", up); cv.addEventListener("pointercancel", up);
  cv.addEventListener("pointerleave", () => { if (hover) { hover = null; queue(); } });
  cv.addEventListener("wheel", ev => { if (opt.small && !ev.ctrlKey && !ev.metaKey) return; ev.preventDefault(); const [x, y] = at(ev); zoom(Math.exp(-ev.deltaY * (ev.ctrlKey ? .01 : .0015)), x, y); }, {passive: false});
  new ResizeObserver(() => {
    if (!cv.isConnected) return;
    const w = box.clientWidth, h = box.clientHeight; if (!w || !h || (w === W && h === H)) return;
    const dpr = devicePixelRatio || 1; W = w; H = h; cv.width = W * dpr; cv.height = H * dpr;
    // 用户自己拖过、缩放过就保留，否则随窗口大小重新居中
    v = mem.view || fit(); draw();
  }).observe(box);
  return {zoom, fit: () => { mem.view = null; v = fit(); queue(); }, redraw: () => { C = palette(box); queue(); }};
}
window.CCGraph = {mount};
})();
