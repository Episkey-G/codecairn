// codecairn ui：页面只读本机 /api/*，文件变了由 /api/events 通知重新拉。没有构建步骤，没有依赖。
// 布局：左边页面导航和文件树（收起后只剩图标），中间是标签页里的笔记，右边是当前笔记的关联、大纲、来源。
(() => {
"use strict";
const $ = id => document.getElementById(id);
const V = $("view"), T = $("top"), RP = $("rp"), APP = $("app");
const {esc} = CCMd;
const ic = (n, c = "i") => `<svg class="${c}"><use href="#i-${n}"/></svg>`;
const FL = {FRESH:"一致", TOUCHED:"有改动", CHANGED:"需复核", GONE:"文件没了", UNKNOWN:"未知"};
const KIND = {op:"操作", troubleshoot:"排障", change:"改动配方", pitfall:"坑", flow:"链路", service:"服务", data:"数据", fact:"现状"};
const FCHIP = {FRESH:"c-ok", TOUCHED:"c-acc", CHANGED:"c-bad", GONE:"c-bad", UNKNOWN:"c-warn"};
const dcls = f => "d-" + (f === "GONE" ? "CHANGED" : f || "UNKNOWN");
// 数字卡片：l 小标题，i 图标，v 数字，u 单位，s 说明，r 标题右边的标签，g 底下的小图，at 让整张卡可点的属性
const stat = ({l, i = "", v, u = "", s = "", r = "", g = "", at = "", vs = ""}) => `<${at ? "button" : "div"} class="kpi" ${at}><span class="lb">${i ? ic(i) : ""}<span>${l}</span>${r}</span><span class="v" style="${vs}">${v}${u ? `<small>${u}</small>` : ""}</span>${s ? `<span class="s">${s}</span>` : ""}${g ? `<span class="g">${g}</span>` : ""}</${at ? "button" : "div"}>`;
const stats = (L, big) => `<div class="kpis ${big ? "big" : ""}" style="--n:${{6: 3, 7: 4}[L.length] || L.length};--m:${{3: 3, 5: 3, 6: 3}[L.length] || 2}">${L.map(stat).join("")}</div>`;
// 占比条：parts 是 [[数量, 颜色, 名字], …]，total 比各段之和大时，剩下的留灰
const meter = (parts, total) => { const sum = total || parts.reduce((a, p) => a + p[0], 0) || 1; return `<span class="mb" role="img" aria-label="${esc(parts.map(p => `${p[2]} ${p[0]}`).join("，"))}">${parts.filter(p => p[0]).map(p => `<i style="--c:${p[1]};flex:0 1 ${p[0] / sum * 100}%" title="${esc(p[2])} ${p[0]}"></i>`).join("")}</span>`; };
// 刻度图：rows 是 [[数, 名字], …]，只给最高的上色
const ticks = rows => { const mx = Math.max(...rows.map(r => r[0])) || 1; return `<span class="tk" role="img" aria-label="最高 ${esc(rows.find(r => r[0] === mx)?.[1] || "0")}">${rows.map(r => `<i class="${r[0] === mx ? "on" : ""}" style="--v:${r[0] / mx * 100}" title="${esc(r[1])}"></i>`).join("")}</span>`; };
const tile = (name, icon = "folder") => `<span class="tile" style="--pc:${pcol(name)}">${ic(icon)}</span>`;
const pill = e => `<span class="chip ${FCHIP[e.fresh] || "c-warn"}">${FL[e.fresh] || esc(e.fresh)}</span>${e.status === "draft" ? ` <span class="chip c-warn">草稿</span>` : ""}`;
const isStale = e => e.fresh === "CHANGED" || e.fresh === "GONE";
const nameOf = e => e.name || e.title;

// 旧 id（改名前、日志里记的）解析到现在的条目
const findEntry = id => (S.data.es || []).find(e => e.id === id) || (S.data.es || []).find(e => (e.aliases || []).includes(id));
const HIST = {}; // 条目 id（或 "*" 全库）→ 修改记录
const loadHist = key => refetch(HIST, key, "history" + (key === "*" ? "?n=300" : "?id=" + encodeURIComponent(key)), {commits: []});
// 单独拉的数据：文件变了先标 stale，旧的照常显示，等新的到了再换，页面不会清空、不跳回顶部
async function refetch(box, key, path, empty = {}) {
  const old = box[key]; if (old && (old.loading || !old.stale || old.busy)) return;
  const cur = box[key] = old ? Object.assign(old, {busy: true, stale: false}) : {loading: true};
  let r; try { r = await api(path); } catch (e) { r = {...empty, error: e.message}; }
  if (box[key] !== cur) return; // 中途换了知识库
  if (cur.stale) r.stale = true; // 拉的时候文件又变了
  box[key] = r; render();
}
const staleAll = box => { for (const k in box) box[k].stale = true; };
const clearAll = (...boxes) => boxes.forEach(b => { for (const k in b) delete b[k]; });
const S = {view:"overview", arg:"", ws:"", data:{}, sel:{entries:"", inbox:""}, det:false, filter:"all", pack:"", mode:"subject", dtab:"body", rpt:"link", sort:"", gweak:"1", tabs:[{h:"overview"}], cur:0, obs:"eff", rf:"all", ri:-1, ud:"30", uf:"used", pf:"all", pe:"", lf:"open", ef:"all", sx:""};
const store = {get(k, d) { try { return JSON.parse(localStorage.getItem("cc." + k)) ?? d; } catch { return d; } }, set(k, v) { try { localStorage.setItem("cc." + k, JSON.stringify(v)); } catch { /* 隐私模式 */ } }};
try { S.ws = localStorage.getItem("cc.ws") || ""; } catch (e) {}
// 写操作的令牌只在终端打开的那个地址里（?t=…）。拿到后存进本标签页，并从地址栏去掉。
let TOKEN = "";
try { TOKEN = new URLSearchParams(location.search).get("t") || sessionStorage.getItem("cc.t") || ""; if (TOKEN) sessionStorage.setItem("cc.t", TOKEN); } catch (e) {}
if (location.search) history.replaceState(null, "", location.pathname + location.hash);

// 知识库管哪些代码：手写的目录，加上按仓库归属自动认的组织
function wsScope(w) {
  const parts = [...(w.match || []), ...(w.owners || []).map(o => o + " 的仓库")];
  return parts.length ? " · 用于 " + parts.map(esc).join("、") : "";
}

// 按小时、按天的统计按浏览器所在时区分桶，不跟 ui 进程的 TZ 走
const TZ = (() => { try { return Intl.DateTimeFormat().resolvedOptions().timeZone || ""; } catch { return ""; } })();
async function api(path) {
  const q = [S.ws ? "ws=" + encodeURIComponent(S.ws) : "", TZ ? "tz=" + encodeURIComponent(TZ) : ""].filter(Boolean).join("&");
  const r = await fetch(`/api/${path}${q ? (path.includes("?") ? "&" : "?") + q : ""}`);
  if (!r.ok) throw new Error((await r.json().catch(() => ({}))).error || r.statusText);
  return r.json();
}
async function load() {
  const [wsl, ov, es, ib, obs, lint, ses, models] = await Promise.all([api("workspaces"), api("overview"), api("entries"), api("inbox"), api("obs"), api("lint"), api("session"), api("models")]);
  Object.assign(S.data, {wsl, ov, es, ib, obs, lint, models});
  staleAll(USE);
  S.rw = ses.writable && !!TOKEN;
  S.data.items = ib.cards.flatMap(c => c.items.map((it, i) => ({...it, id: `${c.file}#${i}`, file: c.file, source: c.source, created: c.created})));
  if (!S.data.items.find(i => i.id === S.sel.inbox)) S.sel.inbox = S.data.items[0]?.id || "";
  buildLinks();
  render();
}

let tt;
function toast(m, ms = 4000) { $("tmsg").textContent = m; $("toast").hidden = false; clearTimeout(tt); tt = setTimeout(() => $("toast").hidden = true, ms); }
$("tclose").onclick = () => $("toast").hidden = true;
// 写操作：POST /api/act/<name>，成功后重新拉数据。危险的操作要点两次。
let busy = false;
async function act(name, body, okMsg, ms) {
  if (busy) return; busy = true;
  try {
    const r = await fetch(`/api/act/${name}${S.ws ? "?ws=" + encodeURIComponent(S.ws) : ""}`, {method: "POST", headers: {"Content-Type": "application/json", "X-Codecairn-Token": TOKEN}, body: JSON.stringify(body)});
    const j = await r.json().catch(() => ({error: r.status === 405 ? "这个页面是只读的：在终端里运行 codecairn ui 打开的页面才能操作" : r.statusText}));
    if (!r.ok) throw new Error(j.error || r.statusText);
    toast(okMsg || (j.msg || "完成").split("\n")[0], ms);
    await load();
  } catch (e) { toast("没成功：" + e.message); }
  finally { busy = false; }
}
function abtn(label, icon, name, body, cls = "", confirm = "", key = "") {
  return `<button class="btn ${cls}" data-act="${name}" data-body="${esc(JSON.stringify(body))}" ${confirm ? `data-confirm="${esc(confirm)}"` : ""}>${icon ? ic(icon) : ""}${label}${key ? ` <kbd>${key}</kbd>` : ""}</button>`;
}
function cmd(c) { return `<div class="cmdline"><code>${esc(c)}</code><button data-copy="${esc(c)}" title="复制">${ic("copy")}</button></div>`; }

// ---------- 条目之间的链接 ----------
// 正文提到另一条的 id（或旧名）就算一条链接；锚定了同一个目录的算“同一段代码”
const LINK = {out: {}, in: {}, code: {}};
const dirOf = p => p.replace(/\*\*.*$/, "").replace(/[^/]*$/, "") || p;
function buildLinks() {
  const es = S.data.es, ids = {}, dirs = {};
  es.forEach(e => { (e.aliases || []).forEach(a => ids[a] = e.id); LINK.out[e.id] = new Set(); LINK.in[e.id] = new Set(); LINK.code[e.id] = new Set(); });
  es.forEach(e => ids[e.id] = e.id);
  es.forEach(e => {
    // 带连字符的 id 出现在哪都认；不带的只认反引号、双链和链接地址里的，免得普通单词被当成链接
    const b = e.body || "", toks = [...(b.match(/[A-Za-z0-9_]+(?:-[A-Za-z0-9_]+)+/g) || []), ...[...b.matchAll(/`([\w.-]+)`|\[\[([^\]|]+)|([\w.-]+)\.md\)/g)].map(m => m[1] || m[2] || m[3])];
    toks.forEach(t => { const to = Object.hasOwn(ids, t) && ids[t]; if (to && to !== e.id) { LINK.out[e.id].add(to); LINK.in[to].add(e.id); } });
    e.anchors.forEach(a => a.paths.forEach(p => { const k = a.repo + ":" + dirOf(p); (dirs[k] = dirs[k] || new Set()).add(e.id); }));
  });
  Object.values(dirs).forEach(s => s.forEach(a => s.forEach(b => { if (a !== b && !LINK.out[a].has(b) && !LINK.in[a].has(b)) LINK.code[a].add(b); })));
}
const stripMd = s => s.replace(/^\s*\|\s*|\s*\|\s*$/g, "").replace(/\s*\|\s*/g, "，").replace(/\[([^\]]+)\]\([^)]*\)/g, "$1").replace(/[`*]|^\s*(#+|>|[-+]|\d+\.)\s+/g, "").trim();
// 正文里提到 words 之一的那一行，截到附近
function snippet(e, words) {
  const low = words.filter(Boolean).map(w => w.toLowerCase());
  for (const raw of (e.body || "").split("\n")) {
    const l = stripMd(raw), at = low.map(w => l.toLowerCase().indexOf(w)).find(i => i >= 0);
    if (at === undefined) continue;
    const from = Math.max(0, at - 24); return (from ? "…" : "") + l.slice(from, from + 96) + (l.length > from + 96 ? "…" : "");
  }
  return "";
}
const mark = (s, words) => { let h = esc(s); const w = words.filter(Boolean).map(x => esc(x).replace(/[.*+?^${}()|[\]\\]/g, "\\$&")); return w.length ? h.replace(new RegExp(`(${w.join("|")})`, "gi"), "<mark>$1</mark>") : h; };
const gistOf = e => { const l = (e.body || "").split("\n").find(x => x.startsWith("> ")); return l ? l.slice(2).replace(/^\*\*速览\*\*[：:]\s*/, "") : ""; };

// ---------- 地址和标签页 ----------
// 地址栏的 # 就是当前标签页的位置。笔记（条目、分类首页）在当前笔记标签里换；页面（图谱、体检…）各占一个标签。
// ⌘/Ctrl 点击或中键在新标签里打开。
const PAGE = {overview:["首页","home"], entries:["全部条目","table"], graph:["关系图谱","graph"], changes:["修改记录","git"], lint:["体检","alert"], obs:["可观测性","pulse"], models:["模型","cpu"], inbox:["待核实","inbox"]};
const parse = h => { const [v, ...r] = String(h || "").split("/"); let arg = ""; try { arg = decodeURIComponent(r.join("/")); } catch { /* 地址写坏了，当没有 */ } return v === "pack" && arg ? {v, arg} : PAGE[v] ? {v, arg: v === "entries" ? arg : ""} : {v: "overview", arg: ""}; };
const hashOf = p => p.arg ? p.v + "/" + encodeURIComponent(p.arg) : p.v;
const isNote = h => /^(entries|pack)\/./.test(h);
const eHash = id => "entries/" + encodeURIComponent(id);
let wantNew = false;
function syncTab() {
  const p = parse(location.hash.slice(1));
  if (p.v === "entries" && p.arg && S.data.es) { const e = findEntry(p.arg); if (e) p.arg = e.id; }
  S.view = p.v; S.arg = p.arg;
  const h = hashOf(p), i = S.tabs.findIndex(t => t.h === h);
  if (S.tabs[S.cur]?.h !== h) {
    if (S.tabs[S.cur]) S.tabs[S.cur].y = S.y || 0;
    if (i >= 0) S.cur = i;
    else {
      let at = -1;
      if (!wantNew && isNote(h)) at = isNote(S.tabs[S.cur]?.h || "") ? S.cur : S.tabs.map(t => isNote(t.h)).lastIndexOf(true);
      if (at >= 0) { S.tabs[at] = {h}; S.cur = at; } else { S.tabs.splice(S.cur + 1, 0, {h}); S.cur = Math.min(S.cur + 1, S.tabs.length - 1); }
    }
    S.goY = S.tabs[S.cur].y || 0;
  }
  wantNew = false;
  store.set("tabs." + S.ws, {tabs: S.tabs.map(t => ({h: t.h})), cur: S.cur});
}
function restoreTabs() {
  const s = store.get("tabs." + S.ws, null);
  S.tabs = Array.isArray(s?.tabs) ? s.tabs.filter(t => typeof t?.h === "string").slice(0, 30).map(t => ({h: hashOf(parse(t.h))})) : [];
  if (!S.tabs.length) S.tabs = [{h: "overview"}];
  S.cur = Math.min(Math.max(s?.cur | 0, 0), S.tabs.length - 1);
}
function go(h, fresh) {
  if (fresh && !S.tabs.some(t => t.h === h)) wantNew = true;
  if (location.hash === "#" + h) { wantNew = false; render(); } else location.hash = h;
}
function closeTab(i) {
  const cur = i === S.cur; S.tabs.splice(i, 1);
  if (!S.tabs.length) S.tabs = [{h: "overview"}];
  if (i < S.cur || S.cur >= S.tabs.length) S.cur = Math.max(0, S.cur - 1);
  if (cur) { S.goY = S.tabs[S.cur].y || 0; history.replaceState(null, "", "#" + S.tabs[S.cur].h); }
  render();
}
function tabInfo(h) {
  const p = parse(h);
  if (p.v === "pack") return [p.arg, "pack", pcol(p.arg)];
  if (p.v === "entries" && p.arg) { const e = findEntry(p.arg); return [e ? nameOf(e) : p.arg, "note", ""]; }
  return [PAGE[p.v][0], PAGE[p.v][1], ""];
}
function tabs() {
  $("tabs").innerHTML = S.tabs.map((t, i) => { const [n, icon, col] = tabInfo(t.h); return `<div class="tab ${i === S.cur ? "on" : ""}" data-tab="${i}" role="tab" aria-selected="${i === S.cur}" tabindex="0" title="${esc(n)}">${col ? `<span class="sq" style="background:${col}"></span>` : ic(icon)}<span>${esc(n)}</span><button data-tabx="${i}" aria-label="关闭 ${esc(n)}">${ic("x")}</button></div>`; }).join("");
  $("tabs").querySelector(".on")?.scrollIntoView({block: "nearest", inline: "nearest"});
}

// ---------- 左边：页面导航和文件树 ----------
const needYou = () => (S.data.lint || []).filter(x => !x.state && (x.kind === "contradiction" || x.kind === "stale"));
function ribbon() {
  const {items = [], lint = [], es = []} = S.data;
  // 第三项：要人处理的用红色标签，只是条数的用灰字
  const R = [["overview",0],["entries",es.length],["graph",0],["changes",0],["lint",lint.filter(x => !x.state).length,1], ...(items.length ? [["inbox",items.length,1]] : []),["obs",0],["models",missingUsed().length,1]];
  const on = v => S.view === v && !S.arg;
  $("nav").innerHTML = R.map(([v, n, al]) => `<a href="#${v}" class="${on(v) ? "on" : ""}" ${on(v) ? `aria-current="page"` : ""} data-tip="${PAGE[v][0]}${n && al ? `（${n}）` : ""}" aria-label="${PAGE[v][0]}${n ? `，${n} ${al ? "项要处理" : "条"}` : ""}">${ic(PAGE[v][1])}<em>${PAGE[v][0]}</em>${n ? `<b class="${al ? "al" : ""}">${al && n > 99 ? "99+" : n}</b>` : ""}</a>`).join("");
}
const hay = e => [e.id, e.name, e.title, e.pack, e.subject, ...(e.aliases || []), ...(e.triggers || [])].join(" ").toLowerCase();
const attention = e => isStale(e) || e.status === "draft";
const tnode = e => `<a class="tn" href="#${eHash(e.id)}" data-goto="${esc(e.id)}" data-nopv title="${esc(e.title)}&#10;${esc(e.id)}">${esc(nameOf(e))}${isStale(e) ? `<span class="dot d-CHANGED" title="${FL[e.fresh]}"></span>` : e.status === "draft" ? `<span class="tdraft">草稿</span>` : ""}</a>`;
let revealed = "";
function tree() {
  const {es = [], wsl = [], ov = {}} = S.data, open = S.open;
  const cur = wsl.find(w => S.ws ? w.name === S.ws : w.current) || wsl[0] || {};
  $("wsName").textContent = cur.name || "codecairn"; $("wsBtn").title = ov.root || "";
  $("wsMenu").innerHTML = wsl.map(w => `<a data-ws="${esc(w.name)}" class="${w === cur ? "on" : ""}">${esc(w.name)}<small>${esc(w.root)}${wsScope(w)}</small></a>`).join("") || "<a>只有一个知识库</a>";
  $("tMode").classList.toggle("on", S.mode === "code"); $("tNeed").classList.toggle("on", S.filter === "review");
  const q = (S.q || "").trim().toLowerCase(), box = $("tree");
  if (q) { // 搜索：先按名字、触发词，再按正文；正文命中的带上那一行
    const ws = q.split(/\s+/), full = es.map(e => ({e, h: hay(e), b: (e.body || "").toLowerCase()})).filter(x => ws.every(w => x.h.includes(w) || x.b.includes(w)));
    const rank = x => ws.every(w => nameOf(x.e).toLowerCase().includes(w) || x.e.id.includes(w)) ? 0 : ws.every(w => x.h.includes(w)) ? 1 : 2;
    full.sort((a, b) => rank(a) - rank(b));
    box.innerHTML = `<div class="tsec">${full.length} 条结果</div>` + full.map(({e}) => { const sn = snippet(e, ws); return `<a class="hit" href="#${eHash(e.id)}" data-goto="${esc(e.id)}" data-nopv><b>${mark(nameOf(e), ws)}</b>${sn ? `<span>${mark(sn, ws)}</span>` : ""}</a>`; }).join("");
  } else {
    const L = S.filter === "review" ? es.filter(attention) : es, all = S.filter === "review";
    const fold = (k, label, n, inner, d, lead = "", link = "") => { const o = all || (open[k] ?? d); return `<div class="tf ${o ? "open" : ""}"><div class="tfh" data-fold="${esc(k)}" data-dflt="${d ? 1 : ""}" tabindex="0" role="button" aria-expanded="${o}">${ic("chev")}${lead}<span>${label}</span><em>${n}</em>${link}</div>${o ? `<div class="tfb">${inner()}</div>` : ""}</div>`; };
    const active = S.view === "entries" && S.arg ? findEntry(S.arg) : null, reveal = active && revealed !== active.id;
    if (reveal) revealed = active.id;
    if (S.mode === "code") {
      const T2 = {}; L.forEach(e => e.anchors.forEach(a => a.paths.forEach(p => { const r = T2[a.repo] = T2[a.repo] || {}; (r[dirOf(p)] = r[dirOf(p)] || new Set()).add(e); })));
      box.innerHTML = Object.keys(T2).sort().map(r => fold("r:" + r, esc(r), new Set(Object.values(T2[r]).flatMap(s => [...s])).size, () => Object.keys(T2[r]).sort().map(d => fold(`d:${r}:${d}`, `<code>${esc(d)}</code>`, T2[r][d].size, () => [...T2[r][d]].map(tnode).join(""), false)).join(""), true, ic("git"))).join("") || `<div class="tempty">没有锚定代码的条目</div>`;
    } else {
      const packs = [...new Set([...(all ? [] : (ov.packs || []).map(p => p.name)), ...L.map(e => e.pack)])].sort();
      box.innerHTML = packs.map(p => {
        const pe = L.filter(e => e.pack === p), subs = []; if (reveal && active.pack === p) open["p:" + p] = true;
        pe.forEach(e => { const k = e.subject_key || ""; let g = subs.find(x => x.k === k); if (!g) subs.push(g = {k, label: e.subject || k, items: []}); g.items.push(e); });
        // 只有一条的主题不单独套一层
        const lone = subs.filter(g => g.k && g.items.length === 1).flatMap(g => g.items); subs.splice(0, subs.length, ...subs.filter(g => !g.k || g.items.length > 1));
        if (lone.length) { const g = subs.find(x => !x.k); g ? g.items.push(...lone) : subs.push({k: "", label: "", items: lone}); }
        return fold("p:" + p, esc(p), pe.length, () => `${all ? "" : `<a class="tn idx" href="#pack/${encodeURIComponent(p)}" data-pack="${esc(p)}">${ic("list")}分类首页</a>`}` + subs.sort((a, b) => !a.k - !b.k || b.items.length - a.items.length).map(g => {
          if (!g.k) return g.items.map(tnode).join("");
          const k = `s:${p}:${g.k}`; if (reveal && g.items.includes(active)) open[k] = true;
          return fold(k, esc(g.label), g.items.length, () => g.items.map(tnode).join(""), es.length <= 12);
        }).join(""), packs.length <= 4, `<span class="sq" style="background:${pcol(p)}"></span>`);
      }).join("") || `<div class="tempty">${all ? "没有要处理的条目" : "还没有条目"}</div>`;
    }
    if (reveal) requestAnimationFrame(() => box.querySelector(".tn.on")?.scrollIntoView({block: "nearest"}));
  }
  const h = "#" + S.tabs[S.cur].h; box.querySelectorAll("a").forEach(a => a.classList.toggle("on", a.getAttribute("href") === h));
}
// 中间顶栏：后退、前进、标题或面包屑，右边放这个页面的开关和操作
function top(title, sub = "", extra = "") { T.innerHTML = `<button class="ib" data-nav="-1" aria-label="后退" title="后退">${ic("back")}</button><button class="ib" data-nav="1" aria-label="前进" title="前进">${ic("arrow")}</button><div class="crumb">${title} <span>${sub}</span></div><div class="sp"></div>${extra}`; }
const seg = (key, opts, cur) => `<div class="seg">${opts.map(o => `<button data-${key}="${o[0]}" class="${cur === o[0] ? "on" : ""}">${o[1]}</button>`).join("")}</div>`;
function status(e) {
  const {es = []} = S.data;
  $("sbInfo").innerHTML = e ? `<span>${LINK.in[e.id].size} 条反向链接</span><span>${(e.body || "").replace(/\s/g, "").length} 字</span>` : `<span>${es.length} 条知识</span>`;
}

// ---------- 首页 ----------
// 结构照知识库的 _index：每个分类先看哪些条目；要人处理的排在最前面；AI 最近改了什么放右边。
const PCOL = ["#7b8cff", "#4fb6a5", "#d9a84e", "#c77dba", "#6aa8e8", "#e07a6a", "#8fbf5a", "#b39ddb"];
const pcol = name => { const ps = (S.data.ov?.packs || []).map(p => p.name).sort(); const i = ps.indexOf(name); return PCOL[(i < 0 ? 0 : i) % PCOL.length]; };
const packDesc = p => p.desc.replace(/（codecairn 按项目自动建的分类）/, "");
// 整理写的“从哪看起”（OVERVIEW.md）：按业务领域分组的先看条目
function areas(p) {
  const out = [];
  String(p.overview || "").split("\n").forEach(l => {
    const h = l.match(/^## (.+)/); if (h) { out.push({name: h[1], items: []}); return; }
    const m = l.match(/^- \[`([^`]+)`\]\([^)]*\)[：:]\s*(.*)/); if (m && out.length) out[out.length - 1].items.push({id: m[1], q: m[2]});
  });
  return out.filter(a => a.items.length);
}
// 没有“从哪看起”时按对象列
function packIndex(p, max) {
  const as = areas(p), es = S.data.es.filter(e => e.pack === p.name);
  const by = {}; if (!as.length) es.forEach(e => { const k = e.subject || e.subject_key || "其他"; (by[k] = by[k] || []).push({id: e.id, q: ""}); });
  const G = as.length ? as : Object.keys(by).sort((a, b) => by[b].length - by[a].length).map(k => ({name: k, items: by[k]}));
  return `<div class="idx-g">${G.map(a => `<section><h4>${esc(a.name)}${a.items.length > 1 ? `<span class="cnt">${a.items.length}</span>` : ""}</h4><ul>${a.items.slice(0, max).map(it => { const e = findEntry(it.id); return e ? `<li><a href="#${eHash(e.id)}" data-goto="${esc(e.id)}"><span>${esc(nameOf(e))}</span>${isStale(e) ? `<span class="chip c-bad">需复核</span>` : e.status === "draft" ? `<span class="chip c-warn">草稿</span>` : ""}</a>${it.q && max > 9 ? `<small>${esc(it.q)}</small>` : ""}</li>` : ""; }).join("")}${a.items.length > max ? `<li class="more"><a data-pack="${esc(p.name)}">还有 ${a.items.length - max} 条</a></li>` : ""}</ul></section>`).join("")}</div>`;
}
// 体检项的标题：条目用短名，矛盾的两条都用短名
const findingName = x => { const n = id => { const e = findEntry(id); return e ? nameOf(e) : id; }; return x.kind === "contradiction" ? x.title.split(" ↔ ").map((t, i) => n(i ? t : x.id)).join(" ↔ ") : x.kind === "stale" || x.kind === "draft" ? n(x.id) : x.title; };
const needRow = x => `<a class="nr" ${findEntry(x.id) ? `data-goto="${esc(x.id)}" href="#${eHash(findEntry(x.id).id)}"` : `data-go="lint"`}><span class="chip ${(LK[x.kind] || [])[0] || ""}">${esc((LK[x.kind] || [, x.kind])[1])}</span><b>${esc(findingName(x))}</b>${x.kind === "contradiction" ? `<span>${esc(x.detail)}</span>` : ""}</a>`;
function activityList(acts, max) {
  // 同一条目连着的几次改动合成一组，不用一行行重复条目名
  const G = []; acts.slice(0, max).forEach(a => { const g = G[G.length - 1]; if (g && g.t === a.target && a.source !== "organize") g.xs.push(a); else G.push({t: a.target, xs: [a]}); });
  let day = "";
  return G.map(g => {
    const a0 = g.xs[0], w = when(a0.time), d = w.replace(/ ?\d\d:\d\d$/, ""), e = findEntry(g.t), pack = a0.source === "organize" && a0.action === "overview";
    const head = d !== day ? `<div class="aday">${esc(day = d)}</div>` : "";
    return `${head}<div class="ag"><div class="agh"><a ${pack ? `data-pack="${esc(g.t)}"` : `data-acto="${esc(g.t)}|${esc(a0.commit || "")}"`} tabindex="0">${esc(e ? nameOf(e) : g.t)}</a><time>${esc(w.slice(d.length).trim())}</time></div>${g.xs.map(a => `<div class="ai ${a.undone ? "undone" : ""}" ${pack ? "" : `data-acto="${esc(a.target)}|${esc(a.commit || "")}"`}><span class="al ${a.action === "dispute" || a.action === "contradiction" ? "w" : ""}">${esc(a.label)}</span>${esc((a.text || a.reason).replace(/`/g, ""))}${a.undone ? "（已撤回）" : a.undo ? `<button data-copy="${esc(a.undo)}" title="复制撤回命令：${esc(a.undo)}" aria-label="复制撤回命令">${ic("undo")}</button>` : ""}</div>`).join("")}</div>`;
  }).join("") || `<div class="tempty">还没有自动动作</div>`;
}
function overview() {
  const {ov, wsl = []} = S.data, f = ov.fresh, packs = ov.packs || [], last = ov.last_distill[0], need = needYou();
  const cur = wsl.find(w => S.ws ? w.name === S.ws : w.current) || wsl[0] || {};
  top("首页");
  const good = f.FRESH + f.TOUCHED, H = S.data.obs.hourly, hits = H.reduce((a, x) => a + x.hit, 0), calls = H.reduce((a, x) => a + x.hit + x.miss, 0);
  const sum = k => packs.reduce((a, p) => a + p[k], 0), lint = S.data.lint || [], open = lint.filter(x => !x.state), queued = lint.filter(x => x.state === "auto").length;
  const kinds = Object.entries(open.reduce((m, x) => { const k = (LK[x.kind] || [, x.kind])[1]; m[k] = (m[k] || 0) + 1; return m; }, {})).sort((a, b) => b[1] - a[1]);
  const K = [
    {l: "知识条目", i: "note", v: ov.entries, s: `${packs.length} 个分类`, r: sum("new_week") ? `<span class="chip c-ok">本周 +${sum("new_week")}</span>` : "", g: meter(packs.map(p => [p.entries, pcol(p.name), p.name])), at: `data-go="entries"`},
    {l: "和代码一致", i: "check", v: ov.entries ? Math.round(good / ov.entries * 100) : "—", u: ov.entries ? "%" : "", s: `${good} / ${ov.entries} 条${ov.checked_at ? `，${esc(when(ov.checked_at))} 巡检` : ""}`, g: meter([[good, "var(--f-ok)", "一致"]], ov.entries)},
    {l: "要你处理", i: "alert", v: open.length, u: "项", s: [esc(kinds.slice(0, 3).map(([k, n]) => `${k} ${n}`).join("、")) + (kinds.length > 3 ? "等" : ""), queued && `另有 ${queued} 项排队等 AI 处理`].filter(Boolean).join("<br>") || "都处理完了", vs: open.length ? "color:var(--bad)" : "", at: `data-go="lint"`},
    {l: "提示了条目", i: "pulse", v: hits, u: "次", r: `<span class="mute">24 小时</span>`, s: calls ? `${calls} 次判断，${Math.round(hits / calls * 100)}% 有条目` : "还没有提问", g: calls ? ticks(H.map(x => [x.hit, `${x.hour} ${x.hit} 次`])) : ""}];
  V.innerHTML = `<div class="ov"><div class="hello"><div><h1>${esc(cur.name || "知识库")}</h1>${last ? `<p>上次沉淀 ${esc(when(last.time))}</p>` : ""}</div></div>
  ${stats(K, true)}
  ${need.length ? `<div class="co bad" style="margin:12px 0 0"><div class="coh">${ic("alert")}<b>${need.length} 条要你看</b><span class="sp"></span><a data-go="lint">去体检</a></div>${need.slice(0, 5).map(needRow).join("")}${need.length > 5 ? `<details><summary>还有 ${need.length - 5} 条</summary>${need.slice(5).map(needRow).join("")}</details>` : ""}</div>` : ""}
  <h2 class="sec">分类<span class="cntc">${packs.length}</span></h2>
  ${packs.map(p => `<section class="pks"><div class="pkh">${tile(p.name)}<h2><a href="#pack/${encodeURIComponent(p.name)}" data-pack="${esc(p.name)}">${esc(p.name)}</a></h2><span class="cntc" title="${p.entries} 条">${p.entries}</span>${p.auto_made ? `<span class="chip c-acc" title="${esc(when(p.auto_made))} 由 AI 按新项目自动建">AI 新建</span>` : ""}<span class="sp"></span>${p.new_week ? `<span class="chip c-ok">本周 +${p.new_week}</span>` : ""}${p.drafts ? `<span class="chip c-warn">${p.drafts} 草稿</span>` : ""}${p.stale ? `<span class="chip c-bad">${p.stale} 待复核</span>` : ""}</div>
    ${p.desc ? `<p class="pd">${esc(packDesc(p))}</p>` : ""}${p.entries ? packIndex(p, 6) : `<p class="ro" style="margin:0 8px 8px">还没有条目</p>`}</section>`).join("") || `<p class="ro">还没有分类。新项目的第一条知识进来时会自动建。</p>`}</div>`;
  RP.innerHTML = `<div class="rph"><b>AI 最近做了什么</b><span class="sp"></span><a data-go="changes">全部</a></div><div class="rpb">${activityList(ov.activity || [], 30)}</div>`;
}
function when(s) {
  const d = new Date(s.endsWith("Z") ? s : s.replace(" ", "T"));
  if (isNaN(d)) return s;
  const now = new Date(), hm = d.toTimeString().slice(0, 5);
  if (d.toDateString() === now.toDateString()) return "今天 " + hm;
  const y = new Date(now - 864e5); if (d.toDateString() === y.toDateString()) return "昨天 " + hm;
  return `${d.getMonth() + 1}月${d.getDate()}日 ${hm}`;
}

// ---------- 条目表、分类首页 ----------
function list(items, key, row) { return items.map(x => `<div class="it ${S.sel[key] === x.id ? "on" : ""}" tabindex="0" data-sel="${key}:${esc(x.id)}">${row(x)}</div>`).join(""); }
const FRANK = {GONE: 0, CHANGED: 1, UNKNOWN: 2, TOUCHED: 3, FRESH: 4};
const COLS = {name: ["条目", e => nameOf(e)], pack: ["分类", e => e.pack], subject: ["主题", e => e.subject || e.subject_key], fresh: ["状态", e => (e.status === "draft" ? 1.5 : FRANK[e.fresh])], verified: ["核实于", e => e.verified_at], used: ["提示 / 打开", e => e.hinted]};
function table(es, noPack) {
  const [k, desc] = (S.sort || "").split(":"), cols = Object.keys(COLS).filter(c => !(noPack && c === "pack"));
  const L = COLS[k] ? es.slice().sort((a, b) => { const x = COLS[k][1](a), y = COLS[k][1](b); return (typeof x === "number" ? x - y : String(x || "").localeCompare(String(y || ""), "zh")) * (desc ? -1 : 1); }) : es;
  const next = c => k !== c ? c + (c === "used" || c === "verified" ? ":d" : "") : c === "used" || c === "verified" ? (desc ? c : "") : desc ? "" : c + ":d";
  return `<div class="tw"><table class="bt"><thead><tr>${cols.map(c => `<th class="c-${c}" aria-sort="${k === c ? (desc ? "descending" : "ascending") : "none"}"><button data-sort="${next(c)}">${COLS[c][0]}${k === c ? (desc ? " ↓" : " ↑") : ""}</button></th>`).join("")}</tr></thead><tbody>${L.map(e => `<tr data-goto="${esc(e.id)}" data-nopv><td class="c-name"><a href="#${eHash(e.id)}" data-goto="${esc(e.id)}">${esc(nameOf(e))}</a><small>${esc(e.name ? e.title : e.id)}</small></td>${noPack ? "" : `<td class="c-pack"><span class="sq" style="background:${pcol(e.pack)}"></span>${esc(e.pack)}</td>`}<td class="c-subject">${esc(e.subject || e.subject_key || "")}</td><td class="c-fresh">${pill(e)}</td><td class="c-verified">${esc(e.verified_at || "—")}</td><td class="c-used">${e.hinted ? `${e.hinted} / ${e.followed}` : "—"}</td></tr>`).join("") || `<tr><td colspan="${cols.length}" class="ro">没有条目</td></tr>`}</tbody></table></div>`;
}
const byState = es => es.filter(e => S.tf === "review" ? attention(e) : S.tf === "ok" ? ["FRESH","TOUCHED"].includes(e.fresh) && e.status !== "draft" : true);
const packSeg = () => { const ps = (S.data.ov.packs || []).map(p => p.name); return ps.length > 1 ? seg("pf2", [["", "全部分类"], ...ps.map(p => [esc(p), esc(p)])], S.pack) : ""; };
function entries() {
  if (S.arg) { const e = findEntry(S.arg); return e ? entry(e) : missing(S.arg); }
  const es = byState(S.data.es.filter(e => !S.pack || e.pack === S.pack));
  top("全部条目", `${es.length} 条`);
  V.innerHTML = `<div class="nt wide"><h1>全部条目</h1><div class="ftr">${packSeg()}${seg("tf", [["","全部"],["review","要处理"],["ok","正常"]], S.tf || "")}</div>${table(es)}</div>`;
}
function missing(id) {
  top(esc(id));
  V.innerHTML = `<div class="empty"><div>找不到条目 <code>${esc(id)}</code>。它可能被归档、合并或改名了，<a class="wl" data-go="changes">在修改记录里找</a>。</div></div>`;
}
function pack() {
  const p = (S.data.ov.packs || []).find(x => x.name === S.arg); if (!p) return missing(S.arg);
  const es = S.data.es.filter(e => e.pack === p.name), as = areas(p);
  top(`<span class="sq" style="background:${pcol(p.name)}"></span>${esc(p.name)}`, "", `<button class="btn sm" data-pchg="${esc(p.name)}">${ic("git")}修改记录</button>`);
  V.innerHTML = `<div class="nt wide"><h1>${tile(p.name)}${esc(p.name)}</h1>${p.desc ? `<p class="nsub">${esc(packDesc(p))}</p>` : ""}
  ${as.length ? `<h2 class="hh" id="h-0">从哪看起</h2><div class="pks">${packIndex(p, 99)}</div>` : ""}
  <h2 class="hh" id="h-1">全部条目<span class="cnt">${es.length}</span></h2>${table(es, true)}
  ${p.repos.length ? `<h2 class="hh" id="h-2">覆盖的仓库<span class="cnt">${p.repos.length}</span></h2><p class="repos">${p.repos.map(r => `<code>${esc(r)}</code>`).join("")}</p>` : ""}</div>`;
  RP.innerHTML = `<div class="rph"><b>关系图</b><span class="sp"></span><a data-go="graph">看全部</a></div><div class="lg-box tall" id="lgraph"></div><div class="rph"><b>最近改动</b></div><div class="rpb">${activityList((S.data.ov.activity || []).filter(a => a.target === p.name || findEntry(a.target)?.pack === p.name), 12)}</div>`;
  mountGraph($("lgraph"), es, "pack:" + p.name, true);
}

// ---------- 条目 ----------
function entry(d) {
  S.sel.entries = d.id;
  const hist = S.dtab === "hist", prop = S.data.ib.proposals.find(p => p.id === d.id), id = {id: d.id}, warn = isStale(d) || d.status === "draft" || prop;
  const acts = S.rw ? `<button class="ib" data-act="open" data-body="${esc(JSON.stringify(id))}" title="在编辑器打开（E）" aria-label="在编辑器打开">${ic("edit")}</button>` : "";
  const verify = prop ? abtn("驳回提议", "x", "drop", id, "sm dang", "再点一次驳回") + abtn("确认核实", "check", "confirm", id, "sm pri", "", "Y")
    : (warn ? abtn("重新检查", "refresh", "check", id, "sm") : `<button class="ib" data-act="check" data-body="${esc(JSON.stringify(id))}" title="重新检查引用的代码" aria-label="重新检查">${ic("refresh")}</button>`) + abtn("我已核实", "check", "stamp", id, "sm" + (warn ? " pri" : ""), "再点一次：把核实提交刷到最新");
  top(`<a href="#pack/${encodeURIComponent(d.pack)}" data-pack="${esc(d.pack)}">${esc(d.pack)}</a>${d.subject ? `<i>/</i>${esc(d.subject)}` : ""}<i>/</i><b>${esc(nameOf(d))}</b>`, "",
    seg("dtab", [["body","正文"],["hist","修改记录"]], hist ? "hist" : "body") + acts + (S.rw && !warn ? verify : ""));
  const c = prop ? `codecairn confirm ${d.id}` : isStale(d) ? `codecairn check ${d.id}` : `codecairn stamp ${d.id}`;
  const notes = d.anchors.filter(a => a.status === "CHANGED" || a.status === "GONE").map(a => `<li><code>${esc(a.repo)}</code> ${a.commits ? `之后有 ${a.commits} 个提交` : FL[a.status]}${a.note ? `：${esc(a.note)}` : ""}</li>`).join("");
  const box = !warn ? "" : `<div class="co ${isStale(d) ? "bad" : "warn"}"><div class="coh">${ic(prop ? "check" : "alert")}<b>${prop ? "有一条核实提议等你确认" : isStale(d) ? "引用的代码变了，内容可能过期" : "草稿，还没核实"}</b><span class="sp"></span>${S.rw ? verify : ""}</div>${prop ? `<p>${esc(prop.proposer === "cli" ? "命令行" : prop.proposer)}，${esc(when(prop.created))}：${esc(prop.note || "没写复核结论")}</p>` : ""}${notes ? `<ul>${notes}</ul>` : ""}${S.rw ? "" : cmd(c)}</div>`;
  const heads = [], body = CCMd.render(d.body, findEntry, heads);
  // 正文自己带的一级标题和标题重复时不再显示一遍
  const html = body.html.replace(/^<h2 id="h-0">([^<]*)<\/h2>/, (m, t) => heads[0].level === 1 ? (heads.shift(), "") : m);
  const pr = (icon, k, v) => `<dt>${ic(icon)}${k}</dt><dd>${v}</dd>`;
  const scope = d.scope === "global" ? "所有项目" : d.anchors.length ? "只在锚定的仓库里提示" : "本库所有目录";
  const props = `<dl class="props">${pr("pulse", "状态", pill(d))}${d.kind ? pr("list", "类型", esc(KIND[d.kind] || d.kind)) : ""}${pr("check", "核实", d.verified_at ? `${esc(d.verified_at)}${d.verified_by ? "，" + esc(d.verified_by) : ""}` : "还没有")}${d.anchors.length ? pr("git", "仓库", [...new Set(d.anchors.map(a => a.repo))].map(r => `<code>${esc(r)}</code>`).join("")) : ""}
    ${S.more ? `${pr("tag", "触发词", d.triggers.map(t => `<span class="tagc">${esc(t)}</span>`).join("") || "无")}${pr("note", "id", `<code>${esc(d.id)}</code>${d.aliases.length ? `<span class="ro">旧名 ${d.aliases.map(esc).join("、")}</span>` : ""}${d.naming.length ? `<span style="color:var(--warn)">${d.naming.map(esc).join("；")}</span>` : ""}`)}${pr("folder", "文件", `<code>${esc(d.path)}</code>`)}${pr("search", "作用域", scope)}${pr("clock", "上次检查", esc(d.checked_at ? when(d.checked_at) : "还没有"))}${pr("chart", "使用", `提示 ${d.hinted} 次会话，之后打开 ${d.followed} 次`)}` : ""}</dl><button class="pmore" data-more>${S.more ? "收起属性" : `更多属性（${d.triggers.length} 个触发词、文件、使用情况）`}</button>`;
  V.innerHTML = `<div class="nt"><h1>${esc(nameOf(d))}</h1>${d.name && d.name !== d.title ? `<p class="nsub">${esc(d.title)}</p>` : ""}${hist ? histView(d.id) : `${props}${box}<article class="mdv">${html}</article>`}</div>`;
  entryPanel(d, hist ? [] : heads);
  status(d);
}
function entryPanel(d, heads) {
  const E = s => [...s].map(findEntry).filter(Boolean), inn = E(LINK.in[d.id]), out = E(LINK.out[d.id]), code = E(LINK.code[d.id]);
  const nClaims = d.anchors.reduce((n, a) => n + Math.max(a.claims.length, a.paths.length ? 1 : 0), 0);
  const item = (e, s) => `<a class="ln" href="#${eHash(e.id)}" data-goto="${esc(e.id)}"><b>${esc(nameOf(e))}${isStale(e) ? `<span class="dot d-CHANGED"></span>` : ""}</b>${s ? `<span>${s}</span>` : ""}</a>`;
  const words = [d.id, ...d.aliases], sec = (t, L, f, empty) => `<div class="rs"><h5>${t}<em>${L.length}</em></h5>${L.map(f).join("") || (empty ? `<div class="tempty">${empty}</div>` : "")}</div>`;
  const tab = S.rpt, n = inn.length + out.length + code.length;
  const min = heads.length ? Math.min(...heads.map(h => h.level)) : 0;
  RP.innerHTML = `<div class="rpt" role="tablist">${[["link","链接",n],["toc","大纲",heads.length],["src","来源",nClaims]].map(t => `<button role="tab" aria-selected="${tab === t[0]}" data-rpt="${t[0]}" class="${tab === t[0] ? "on" : ""}">${t[1]}<em>${t[2] || ""}</em></button>`).join("")}</div>
  <div class="rpp ${tab === "link" ? "on" : ""}">${n ? `<div class="lg-box" id="lgraph"></div>` : ""}${sec("反向链接", inn, e => item(e, mark(snippet(e, words), words)), "还没有条目提到这条")}${sec("链接到", out, e => item(e, ""), "正文没有提到别的条目")}${code.length ? sec("引用同一段代码", code, e => item(e, "")) : ""}</div>
  <div class="rpp ${tab === "toc" ? "on" : ""}">${heads.map(h => `<a class="oh" style="--d:${h.level - min}" data-head="${h.id}" tabindex="0">${esc(h.text)}</a>`).join("") || `<div class="tempty">没有小标题</div>`}</div>
  <div class="rpp ${tab === "src" ? "on" : ""}">${d.anchors.map(a => `<div class="rs src"><h5><span class="dot ${dcls(a.status)}"></span>${esc(a.repo)}<em>${esc(FL[a.status] || "未检查")}</em></h5><p class="ro">核实到 <code>${esc((a.verified || "无").slice(0, 12))}</code>${a.commits ? `，之后 ${a.commits} 个提交` : ""}${a.local ? "" : "。本机没有登记这个仓库"}</p>${a.claims.map(c => `<div class="cl"><div>${esc(c.text)}</div><code>${esc(c.file)}</code>${c.fingerprint ? `<pre>${esc(c.fingerprint)}</pre>` : ""}</div>`).join("") || a.paths.map(p => `<div class="cl"><code>${esc(p)}</code></div>`).join("")}</div>`).join("") || `<div class="tempty">这条没有锚定代码</div>`}</div>`;
  if (n && tab === "link") mountGraph($("lgraph"), [d, ...new Set([...inn, ...out, ...code.slice(0, 12)])], "e:" + d.id, true, d.id);
}

// ---------- 关系图谱 ----------
let G = null;
function mountGraph(box, es, key, small, focus) {
  if (!box) return null;
  const ids = new Set(es.map(e => e.id)), weak = small || S.gweak === "1", edges = [];
  es.forEach(e => { LINK.out[e.id].forEach(t => { if (ids.has(t) && !(LINK.out[t].has(e.id) && t < e.id)) edges.push({s: e.id, t}); }); if (weak) LINK.code[e.id].forEach(t => { if (ids.has(t) && e.id < t && (!focus || e.id === focus || t === focus)) edges.push({s: e.id, t, weak: true}); }); });
  const q = () => (S.gq || "").trim().toLowerCase();
  return CCGraph.mount(box, {nodes: es.map(e => ({id: e.id, label: nameOf(e), color: pcol(e.pack), group: focus ? "" : e.pack, focus: e.id === focus, bad: isStale(e)})), edges},
    {key: S.ws + "|" + key, small, padRight: small || innerWidth <= 760 ? 0 : 200, open: (id, ev) => go(eHash(id), ev.metaKey || ev.ctrlKey), hit: small ? null : id => !q() || hay(findEntry(id) || {}).includes(q())});
}
function graph() {
  const es = S.data.es.filter(e => !(S.goff || {})[e.pack]), packs = S.data.ov.packs || [];
  const links = es.reduce((n, e) => n + LINK.out[e.id].size, 0), lone = es.filter(e => !LINK.out[e.id].size && !LINK.in[e.id].size).length;
  top("关系图谱", `${es.length} 条知识，${links} 个链接`);
  V.innerHTML = `<div class="gv"><div class="gb" id="gbox" role="img" aria-label="条目关系图，${es.length} 条知识、${links} 个链接。同样的条目在左侧文件树里可以逐条打开"></div>
  <div class="gc"><input id="gq" type="search" placeholder="高亮条目" value="${esc(S.gq || "")}" autocomplete="off" aria-label="在图谱里高亮条目">
    ${packs.map(p => `<label><input type="checkbox" data-goff="${esc(p.name)}" ${(S.goff || {})[p.name] ? "" : "checked"}><span class="sq" style="background:${pcol(p.name)}"></span>${esc(p.name)}<em>${p.entries}</em></label>`).join("")}
    <label class="sepa"><input type="checkbox" id="gweak" ${S.gweak === "1" ? "checked" : ""}><span class="dash"></span>引用同一段代码</label>
    <p>实线是正文里互相提到。红圈是需要复核。${lone ? `${lone} 条还没有和别的条目互链。` : ""}</p></div>
  <div class="gz"><button class="ib" data-gz="1.3" aria-label="放大" title="放大">${ic("plus")}</button><button class="ib" data-gz="0.77" aria-label="缩小" title="缩小">${ic("minus")}</button><button class="ib" data-gz="0" aria-label="适应窗口" title="适应窗口">${ic("fit")}</button></div></div>`;
  G = mountGraph($("gbox"), es, "all");
  $("gq").oninput = ev => { S.gq = ev.target.value; G.redraw(); };
}

// ---------- 修改记录 ----------
const WHO = {triage: "c-acc", reverify: "c-ok", tune: "c-ok", mv: "", claim: "", tool: "", human: "c-warn"};
function diffView(f, open) {
  // 新建的文件默认收起（整篇都是 +），改动默认显示前 14 行
  const n = f.lines.length, cut = open ? n : f.new ? 0 : Math.min(n, 14);
  const rows = f.lines.slice(0, cut).map(l => `<div class="dl d${l.k === "+" ? "a" : l.k === "-" ? "d" : l.k === "@" ? "h" : "c"}"><span class="sg">${l.k === "@" ? "" : esc(l.k)}</span><span class="tx">${esc(l.k === "@" ? l.t.replace(/^@@[^@]*@@ ?/, "⋯ ") : l.t) || "&nbsp;"}</span></div>`).join("");
  return `<div class="dfv">${rows}${n > cut ? `<button class="dmore" data-dopen="1">${cut ? `展开其余 ${n - cut} 行` : `看全文 ${n} 行`}</button>` : ""}</div>`;
}
// 提交说明的标题：去掉 “codecairn triage:” 前缀；在条目自己的记录里再去掉条目 id
function subj(c, ctx) {
  let t = c.subject.replace(/^codecairn [a-z]+: ?/, "").replace(/^tune: /, "");
  if (ctx !== "*") t = t.replace(new RegExp("\\s*" + ctx.replace(/[-]/g, "\\-") + "\\s*"), " ").trim();
  return t || c.subject;
}
function commitCard(c, ctx) {
  const hl = S.hl && (c.sha.startsWith(S.hl) || S.hl.startsWith(c.short));
  const files = ctx === "*" ? c.files : c.files.slice(0, 1);
  const msg = c.body ? c.body.split("\n").filter(x => x.trim()).slice(0, 6).join("\n") : "";
  return `<div class="cm ${hl ? "hl" : ""}" data-sha="${esc(c.short)}">
    <div class="cm-h"><span class="chip ${WHO[c.kind] || ""}">${esc(c.who)}</span>${ctx !== "*" && c.files[0]?.new ? `<span class="chip c-ok">新建</span>` : ""}<span class="cm-s">${esc(subj(c, ctx))}</span><span class="sp"></span><span class="cm-t" title="${esc(c.time)}">${esc(when(c.time))}</span></div>
    ${msg ? `<p class="cm-b">${esc(msg)}</p>` : ""}
    ${files.map(f => `${ctx === "*" ? `<div class="cm-f"><a class="wl" data-goto="${esc(f.entry)}"><code>${esc(f.entry)}</code></a><span class="mute">${esc(f.pack)}</span>${f.new ? `<span class="chip c-ok">新建</span>` : f.gone ? `<span class="chip c-bad">删除</span>` : ""}<span class="sp"></span><span class="ad">+${f.add}</span><span class="dd">−${f.del}</span></div>` : ""}${diffView(f, hl || S.dopen === c.sha + f.entry).replace('data-dopen="1"', `data-dopen="${esc(c.sha + f.entry)}"`)}`).join("")}
    <div class="cm-x"><code class="mute">${esc(c.short)}</code>${c.author && c.kind === "human" ? `<span class="mute">${esc(c.author)}</span>` : ""}<span class="sp"></span>${c.undo ? `<button class="ac-u on" data-copy="${esc(c.undo)}" title="复制撤回命令">${ic("back")}撤回</button>` : ""}</div></div>`;
}
function histView(id) {
  const h = HIST[id];
  if (!h || h.stale) loadHist(id);
  if (!h) { return `<div class="empty" style="height:auto;padding:28px">读修改记录…</div>`; }
  if (h.loading) return `<div class="empty" style="height:auto;padding:28px">读修改记录…</div>`;
  if (h.git === false) return `<p class="ro">知识库不是 git 仓库，没有修改记录。建议 git init，codecairn 的每次自动写入都会单独提交。</p>`;
  if (!h.commits.length) return `<p class="ro">${h.error ? esc(h.error) : "这条还没有提交过的修改。"}</p>`;
  return `<div class="cms">${h.commits.map(c => commitCard(c, id)).join("")}</div>`;
}

// ---------- 修改记录（全库）----------
function changes() {
  const h = HIST["*"];
  const fw = S.cw || "all";
  top("修改记录", "知识库里每一次改动", seg("cw", [["all","全部"],["ai","AI"],["human","人工"]], fw));
  if (!h || h.stale) loadHist("*");
  if (!h || h.loading) { V.innerHTML = `<div class="empty">读修改记录…</div>`; return; }
  if (h.git === false) { V.innerHTML = `<div class="empty">知识库不是 git 仓库，没有修改记录</div>`; return; }
  const all = h.commits.map(c => ({...c, files: c.files.filter(f => !S.pack || f.pack === S.pack)}))
    .filter(c => c.files.length && (fw === "all" || (fw === "human" ? c.kind === "human" : c.kind !== "human")));
  // 一次只画一部分；从别处跳到某次改动时至少画到那一条
  const at = S.hl ? all.findIndex(c => c.sha.startsWith(S.hl) || S.hl.startsWith(c.short)) : -1, max = Math.max(+S.cn || 40, at + 1), L = all.slice(0, max);
  const days = []; L.forEach(c => { const d = when(c.time).replace(/ \d\d:\d\d$/, ""); let g = days.find(x => x.d === d); if (!g) days.push(g = {d, cs: []}); g.cs.push(c); });
  V.innerHTML = `<div class="ov nar"><div class="ftr">${packSeg()}</div>${days.map(g => `<div class="day"><h4>${esc(g.d)}<span class="cnt">${g.cs.length}</span></h4><div class="cms">${g.cs.map(c => commitCard(c, "*")).join("")}</div></div>`).join("") || `<div class="empty" style="height:auto;padding:40px">没有修改记录</div>`}${all.length > max ? `<button class="btn more" data-cn="${max + 40}">再显示 ${Math.min(40, all.length - max)} 次（还有 ${all.length - max} 次）</button>` : ""}</div>`;
  if (S.hl) V.querySelector(".cm.hl")?.scrollIntoView({block: "center"});
}

// ---------- 待核实 ----------
function inbox() {
  const {items, ib} = S.data;
  top("待核实", `${items.length} 条候选 · ${ib.proposals.length} 条提议`);
  const d = items.find(i => i.id === S.sel.inbox) || items[0];
  const row = c => `<span class="dot" style="background:${c.conflict ? "var(--bad)" : c.target === "new" ? "var(--ok)" : "var(--acc)"}"></span><div><div class="tt">${esc(c.claim)}</div><div class="mt"><span>${esc(c.tag)}</span><span class="mono">→ ${esc(c.target)}</span><span>${esc(when(c.created))}</span></div></div>`;
  const props = ib.proposals.map(p => `<div class="it" tabindex="0" data-goto="${esc(p.id)}"><span class="dot" style="background:var(--warn)"></span><div><div class="tt">${esc(p.id)}：${esc(p.note || "等你确认入包")}</div><div class="mt"><span>${esc(p.proposer)}</span><span>${esc(when(p.created))}</span></div></div></div>`).join("");
  V.innerHTML = `<div class="panes ${S.det ? "det" : ""}"><div class="lp">${props ? `<div class="group"><span>等你确认入包</span><span>${ib.proposals.length}</span></div>${props}` : ""}<div class="group"><span>沉淀出的候选</span><span>${items.length}</span></div>${list(items, "inbox", row) || `<div class="empty" style="height:auto;padding:40px">${ic("check")}没有要你处理的候选</div>`}${ib.queued ? `<div class="empty" style="height:auto;padding:12px 16px">另有 ${ib.queued} 条等自动分诊，每天的定时任务会处理</div>` : ""}</div><div class="dp">${d ? candDetail(d) : `<div class="empty">${ic("check")}都处理完了</div>`}</div></div>`;
}
function candDetail(c) {
  const target = S.data.es.find(e => e.id === c.target);
  return `<div class="dw"><button class="btn back" data-back style="margin-bottom:12px">${ic("back")}返回</button><div class="meta"><span class="chip ${c.conflict ? "c-bad" : c.target === "new" ? "c-ok" : "c-acc"}">${esc(c.tag)}</span><span class="chip">置信度 ${esc(c.confidence)}</span></div><h2>${esc(c.claim)}</h2>
  <dl class="props"><dt>目标条目</dt><dd>${target ? `<a class="wl" data-goto="${esc(target.id)}">${esc(target.title)}</a>` : c.target === "new" ? "新建一条" : `<code>${esc(c.target)}</code>`}</dd><dt>来源</dt><dd>${esc(c.source)} · ${esc(when(c.created))}</dd><dt>证据</dt><dd>${esc(c.evidence)}</dd>${c.note ? `<dt>说明</dt><dd>${esc(c.note)}</dd>` : ""}${c.why ? `<dt>为什么要你看</dt><dd>${esc(c.why)}</dd>` : ""}<dt>候选卡</dt><dd class="mono">${esc(c.file)}</dd></dl>
  ${c.confidence === "低" ? `<div class="note">${ic("alert")}<span>置信度低，先在代码里确认再采纳。</span></div>` : ""}
  ${target ? `<h4>目标条目的速览</h4><article class="mdv box" style="padding:4px 16px">${CCMd.render((target.body.split("\n").find(l => l.startsWith("> ")) || target.body.split("\n").find(l => l.trim()) || ""), findEntry).html}</article>` : ""}</div>
  ${S.rw ? (() => { const n = S.data.items.filter(i => i.file === c.file).length; return `<div class="bar">${abtn("打开候选卡", "edit", "open", {file: c.file}, "", "", "E")}${target ? `<button class="btn" data-goto="${esc(target.id)}">${ic("book")}去改目标条目</button>` : ""}<span class="sp" style="flex:1"></span>${abtn(n > 1 ? `处理完了，归档这张卡（${n} 条）` : "处理完了，归档", "check", "archive", {file: c.file}, "pri", n > 1 ? `再点一次：这张卡的 ${n} 条一起归档` : "", "A")}</div>`; })()
    : `<div class="bar"><span class="ro">${ic("edit")}只读：核实后改条目，再归档这张卡</span><span class="sp" style="flex:1"></span>${cmd(`codecairn inbox done ${c.file}`)}</div>`}`;
}

// ---------- 体检 ----------
const LK = {observe:["c-acc","等你判断"], "fb-incorrect":["c-bad","条目说错"], "fb-incomplete":["c-warn","条目不全"], "fb-wrong":["c-warn","用错条目"], "fb-missed":["c-warn","该用没用"], "fb-irrelevant":["","打开了用不上"], stale:["c-bad","需复核"], conflict:["c-bad","冲突"], contradiction:["c-bad","条目矛盾"], "structure-error":["c-bad","结构错误"], gap:["c-warn","知识缺口"], recur:["c-warn","反复出现"], topic:["c-acc","新主题"], missed:["c-warn","路由漏了"], blocked:["c-acc","范围外命中"], overlap:["","可能重复或冲突"], unlinked:["","缺互链"], draft:["c-warn","草稿"], "no-triggers":["","缺触发词"], naming:["","命名"], structure:["","结构提醒"], unused:["","没用过"]};
const LS = {done:["c-ok","AI 已处理"], auto:["c-acc","排队中"], wait:["","等再次出现"], tip:["","可选建议"]};
function lint() {
  const all = S.data.lint, open = all.filter(x => !x.state), order = Object.keys(LK);
  const n = st => all.filter(x => x.state === st).length, nd = n("done"), na = n("auto"), nw = n("wait"), nt = n("tip");
  const SF = [["open", "要你处理", "alert", open.length, "过期、冲突、结构错误，AI 处理不了的"], ["auto", "排队中", "clock", na, S.data.obs.triage.pending ? "过期条目、草稿和知识缺口，候选另算" : "等 AI 处理"], ["done", "AI 已处理", "check", nd, "写进条目、已修好、搁置或只记录"], ["wait", "等再次出现", "refresh", nw, "再有会话同样问，自动补触发词"], ["tip", "可选建议", "list", nt, "反复出现、缺互链、命名等"]];
  const L = S.lf === "all" ? all : all.filter(x => (x.state || "open") === S.lf);
  top("体检", `${open.length} 项要处理`);
  const g = order.map(k => [k, L.filter(x => x.kind === k)]).filter(x => x[1].length);
  const ch = x => x.state ? `<span class="chip ${LS[x.state][0]}" style="margin-right:6px">${LS[x.state][1]}</span>` : "";
  const row = x => `<div class="lint${x.state === "done" ? " done" : ""}" ${S.data.es.find(e => e.id === x.id) ? `data-goto="${esc(x.id)}"` : ""}><div style="flex:1"><b>${ch(x)}${esc(findingName(x))}</b><div class="m">${esc(x.detail)}</div></div>${x.decision ? (S.rw ? `${abtn("同意", "check", "decide-agree", {id: x.decision})}${abtn("不同意", "", "decide-disagree", {id: x.decision})}` : `<code class="ro">codecairn decisions agree ${esc(x.decision)}</code>`) : `<code class="ro">${esc(x.id)}</code>`}</div>`;
  V.innerHTML = `<div class="ov"><div class="hello"><div><h1>${open.length ? `${open.length} 个地方要你看一眼` : "没有要你处理的"}</h1><p>最近 30 天知识库没用好的地方，加上不调模型的检查。${esc(queueText(S.data.obs.triage.max_usd_per_day))}</p></div>${seg("lf", [["all", `全部 ${all.length}`]], S.lf)}</div>
  ${stats(SF.map(([k, l, i, v, t]) => ({l, i, v, s: t, vs: k === "open" && v ? "color:var(--bad)" : "", at: `data-lf="${k}" aria-pressed="${S.lf === k}"`})))}
  ${g.map(([k, xs]) => `<div class="card"><h3><span class="chip ${LK[k][0]}">${LK[k][1]}</span><span class="cnt">${xs.length}</span></h3>${xs.slice(0, 30).map(row).join("")}${xs.length > 30 ? `<details class="rest"><summary>再显示 ${xs.length - 30} 条</summary>${xs.slice(30).map(row).join("")}</details>` : ""}</div>`).join("") || `<div class="empty" style="height:auto">${ic("check")}这一类现在没有</div>`}</div>`;
}

// ---------- 可观测性 ----------
function obs() {
  top("可观测性", "只看本机记录", seg("obs", [["eff","效果"],["ses","会话"],["use","知识使用"],["prob","问题"],["sum","运行"],["route","路由日志"],["distill","沉淀与花费"]], S.obs));
  ({eff: obsEff, ses: obsSes, sum: obsSum, use: obsUse, prob: obsProb, route: obsRoute, distill: obsDistill})[S.obs]();
}
// 知识使用、问题：按时间窗口（7 / 30 / 90 天）单独拉，切过去才拉
const USE = {};
const loadUse = d => refetch(USE, d, "usage?days=" + d);
function useData() {
  const u = USE[S.ud];
  if (!u || u.stale) loadUse(S.ud);
  if (!u || u.loading) { V.innerHTML = `<div class="empty">正在统计…</div>`; return null; }
  if (u.error) { V.innerHTML = `<div class="empty">统计失败：${esc(u.error)}</div>`; return null; }
  return u;
}
const pc = (a, b) => b ? Math.round(a / b * 100) : 0;
const FB = {missed:["c-warn","该用没用"], wrong:["c-warn","用错条目"], incorrect:["c-bad","条目说错"], incomplete:["c-warn","条目不全"], irrelevant:["","打开了用不上"]};
const FST = {fixed:["c-ok","已处理"], pending:["c-acc","排队中"], logged:["","只记录"]};
const elink = (id, label) => `<a class="ul" data-goto="${esc(id)}">${esc(label || id)}</a>`;
const hlink = id => `<a class="ul h" data-hist="${esc(id)}" title="看这条的修改记录">${ic("git")}修改记录</a>`;
// 次数的纵轴上限：取偶数或整十，中间那条刻度才是整数
const axisMax = n => n <= 10 ? Math.max(4, Math.ceil(n / 2) * 2) : Math.ceil(n / 10) * 10;
// 按天堆叠的柱状图：series = [[字段, 颜色, 名字], …]，line 是叠在上面的折线字段
function dayChart(box, rows, series, line) {
  const draw = () => { if (!box.isConnected || box.clientWidth < 100 || box.clientHeight < 60) return;
    const W = box.clientWidth, Hh = box.clientHeight, L = 30, B = 22, Tp = 8, n = rows.length, tot = r => series.reduce((a, s) => a + r[s[0]], 0);
    const mx = axisMax(Math.max(...rows.map(r => Math.max(tot(r), line ? r[line[0]] : 0)))), bw = (W - L) / n, y = v => Tp + (Hh - Tp - B) * (1 - v / mx);
    let g = ""; for (let i = 0; i <= 2; i++) { const v = mx * i / 2; g += `<line x1="${L}" x2="${W}" y1="${y(v)}" y2="${y(v)}" stroke="var(--line)"/><text x="${L - 6}" y="${y(v) + 4}" text-anchor="end">${v}</text>`; }
    const step = Math.max(1, Math.ceil(n / (W < 520 ? 5 : 10)));
    rows.forEach((r, i) => { const X = L + i * bw + bw * .16, w = Math.max(1, bw * .68); let acc = 0;
      series.forEach(s => { const v = r[s[0]]; if (v) g += `<rect x="${X}" y="${y(acc + v)}" width="${w}" height="${y(acc) - y(acc + v)}" fill="${s[1]}" rx="${Math.min(2, w / 3)}"><title>${r.day} ${s[2]} ${v}</title></rect>`; acc += v; });
      if ((n - 1 - i) % step === 0) g += `<text x="${X + w / 2}" y="${Hh - 6}" text-anchor="${i === n - 1 ? "end" : "middle"}">${r.day.slice(5).replace("-", "/")}</text>`; });
    if (line) g += `<polyline points="${rows.map((r, i) => `${(L + i * bw + bw / 2).toFixed(1)},${y(r[line[0]]).toFixed(1)}`).join(" ")}" fill="none" stroke="${line[1]}" stroke-width="1.5" stroke-linejoin="round"/>`;
    box.innerHTML = `<svg>${g}</svg>`; };
  new ResizeObserver(draw).observe(box);
}
function obsUse() {
  const u = useData(); if (!u) return;
  const UD = [["given", "var(--f-acc)", "给到提示"], ["missed", "var(--f-warn)", "没给到"], ["none", "var(--f-none)", "不需要或库里没有"], ...(u.daily.some(d => d.unknown) ? [["unknown", "var(--line)", "判断不了"]] : [])];
  const t = u.totals, E = u.entries, win = seg("ud", [["7","7 天"],["30","30 天"],["90","90 天"]], S.ud);
  const unused = E.filter(e => !e.hinted && !e.opened), prob = E.filter(e => Object.keys(e.problems).length || e.undone);
  const L = (S.uf === "unused" ? unused : S.uf === "prob" ? prob : E.filter(e => e.hinted || e.opened))
    .slice().sort((a, b) => S.uf === "unused" ? (a.last || "").localeCompare(b.last || "") : (b.hinted + b.organic) - (a.hinted + a.organic) || b.opened - a.opened);
  const nP = e => Object.values(e.problems).reduce((a, b) => a + b, 0) + e.undone;
  // 分母只算需要知识库的提问：去掉不是用户问的、不需要或知识库里没有的（见 gaps.Needs）
  const given = t.need_given || 0, need = given + (t.need_missed || 0), rate = pc(given, need), from = u.need_since ? `从 ${when(u.need_since)} 开始算` : "";
  const K = [["需要知识库的提问", need, "次", `另有 ${t.need_none || 0} 次不需要或库里没有、${t.auto || 0} 次不是你问的`], ["得到提示", need ? rate : "—", need ? "%" : "", `${given} 次给到，${t.need_missed || 0} 次没给到`, need ? meter([[given, "var(--f-acc)", "给到"]], need) : ""], ["提示后真的打开", pc(t.followed, t.hinted), "%", `${t.followed || 0} / ${t.hinted || 0} 次（会话 × 条目）`, t.hinted ? meter([[t.followed || 0, "var(--f-ok)", "打开"]], t.hinted) : ""], ["自己翻到", t.organic || 0, "次", t.catalog ? `另有 ${t.catalog} 次从目录挑中` : ""], ["用到的条目", `${t.entries_used || 0}`, `/ ${t.entries || 0}`, `${unused.length} 条这段时间没用到`, t.entries ? meter([[t.entries_used || 0, "var(--f-acc)", "用到"]], t.entries) : ""], ["注入字数", t.inject_sessions ? `${t.inject_chars_median}` : "—", t.inject_sessions ? "字/会话" : "", t.inject_sessions ? `最多的会话 ${t.inject_chars_max} 字` : "还没有记录"]];
  const mxP = Math.max(...u.packs.map(p => p.hinted + p.organic), 1);
  V.innerHTML = `<div class="ov"><div class="hello"><div><h1>${need ? `需要知识库的提问，${rate}% 得到了提示` : t.asked ? `最近 ${u.days} 天没有需要知识库的提问` : `最近 ${u.days} 天没有提问记录`}</h1><p>${u.log_prompts === "off" ? "提问原文没记（route.log_prompts: off），算不出来。" : esc(from)}</p></div>${win}</div>
  ${stats(K.map(([l, v, u, t, g]) => ({l, v, u, s: esc(t), g})))}
  <div class="card"><h3>每天的提问<span class="lg">${UD.map(x => `<span><i style="background:${x[1]}"></i>${x[2]}</span>`).join("")}<span><i style="background:var(--f-ok);height:2px;vertical-align:3px"></i>打开条目</span></span></h3><div class="fig" id="ufig"></div></div>
  <div class="card"><h3>按分类<span class="lg">浅色是被提示，深色是提示后打开；点一行看这个分类的条目</span></h3>${u.packs.map(p => `<div class="urow" data-pack="${esc(p.pack)}" style="cursor:pointer;grid-template-columns:minmax(0,200px) minmax(0,1fr) auto"><span style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap"><b style="font-weight:500">${esc(p.pack)}</b> <span class="mute">${p.used}/${p.entries} 条用到</span></span><span class="ub"><i style="width:${p.hinted / mxP * 100}%"></i><i style="width:${p.followed / mxP * 100}%"></i></span><em>提示 ${p.hinted} · 打开 ${pc(p.followed, p.hinted)}%${p.catalog ? ` · 目录挑中 ${p.catalog}` : ""}${p.organic ? ` · 自己翻到 ${p.organic}` : ""}${p.problems ? ` · <span style="color:var(--warn)">问题 ${p.problems}</span>` : ""}</em></div>`).join("") || `<div class="job"><div class="m">还没有分类</div></div>`}</div>
  <div class="ftr" style="margin-top:20px">${seg("uf", [["used",`用到的 ${E.length - unused.length}`],["prob",`有问题的 ${prob.length}`],["unused",`没用到的 ${unused.length}`]], S.uf)}</div>
  <div class="card" style="overflow-x:auto"><table class="log wide"><thead><tr><th>条目</th><th>分类</th><th class="num">提示</th><th class="num">提示后打开</th><th class="num">自己翻到</th><th class="num">问题</th><th>最近用到</th><th></th></tr></thead><tbody>${L.slice(0, 300).map(e => `<tr><td>${elink(e.id, e.title)}<div class="mute mono" style="font-size:11.5px">${esc(e.id)}${e.fresh === "CHANGED" || e.fresh === "GONE" ? ` · <span style="color:var(--bad)">${FL[e.fresh]}</span>` : ""}${e.status === "draft" ? " · 草稿" : ""}</div></td><td class="nw">${esc(e.pack)}</td><td class="num">${e.hinted || ""}</td><td class="num">${e.hinted ? `${e.followed} <span class="mute">${pc(e.followed, e.hinted)}%</span>` : ""}</td><td class="num">${e.organic ? `<span style="color:var(--warn)">${e.organic}</span>` : ""}</td><td class="num">${nP(e) ? `<a class="ul" data-uprob="${esc(e.id)}" style="color:var(--warn)">${nP(e)}</a>` : ""}</td><td class="t">${e.last ? esc(when(e.last)) : `<span class="mute">从没用过</span>`}</td><td>${hlink(e.id)}</td></tr>`).join("") || `<tr><td colspan="8" class="mute">没有</td></tr>`}</tbody></table></div>
  ${S.uf === "unused" && unused.length ? `<p class="mute" style="margin:10px 2px">没用到的条目不会被删；过期又 ${u.dormant_days} 天没用到的算休眠，不提醒、不自动复核。</p>` : ""}</div>`;
  dayChart($("ufig"), u.daily, UD, ["opens", "var(--f-ok)"]);
}
function obsProb() {
  const u = useData(); if (!u) return;
  const bt = u.by_type, bs = u.by_state, n = u.problems.length, win = seg("ud", [["7","7 天"],["30","30 天"],["90","90 天"]], S.ud);
  // 同一句提问、同一条目、同一种情况合成一行（新的在前，记下次数和会话数）
  const P = Object.values(u.problems.filter(p => (S.pf === "all" || p.type === S.pf) && (!S.pe || p.entry === S.pe)).reduce((m, p) => {
    const k = p.q && (p.type === "missed" || p.type === "wrong") ? [p.type, p.entry, p.q].join("\0") : p.key;
    if (m[k]) { m[k].n++; m[k].ss.add(p.session_id); } else m[k] = {...p, n: 1, ss: new Set([p.session_id])};
    return m; }, {}));
  const top = Object.values(u.problems.reduce((m, p) => { const k = p.entry; (m[k] = m[k] || {id: k, title: p.title, n: 0, types: {}}).n++; m[k].types[p.type] = (m[k].types[p.type] || 0) + 1; return m; }, {})).sort((a, b) => b.n - a.n).slice(0, 8);
  // 按每 100 次提问折算：用得多时次数自然多，只看次数分不清是变差还是用得多
  const asked = u.totals.asked || 0, pv = u.prev_by_type, pa = u.totals.prev_asked, per = (k, m) => m ? (k / m * 100).toFixed(1) : "—";
  const K = [...Object.keys(FB).map(k => [FB[k][1], per(bt[k] || 0, asked), "/ 百次提问", `${bt[k] || 0} 次${pv && pa ? ` · 前 ${u.days} 天 ${per(pv[k] || 0, pa)}` : ""}`]), ["运行出错", u.fails.length, "次", `改错被撤回 ${u.undos.length} 次`]];
  const c = u.cost, ct = Object.values(c).reduce((a, b) => a + b, 0);
  V.innerHTML = `<div class="ov"><div class="hello"><div><h1>${n ? `每 100 次提问，${per(n, asked)} 次知识库没用好` : `最近 ${u.days} 天没有发现知识库没用好的情况`}</h1><p>${n ? `${u.days} 天 ${asked} 次提问，${n} 次没用好：${bs.fixed || 0} 次已处理，${bs.pending || 0} 次在处理，${bs.logged || 0} 次只记录。` : ""}${u.feedback_auto ? "" : "要开 feedback.auto 才会检查条目说错、不全。"}</p></div>${win}</div>
  ${stats(K.map(([l, v, u, t]) => ({l, v, u, s: esc(t), vs: +v && (l === "条目说错" || l === "运行出错") ? "color:var(--bad)" : ""})))}
  <div class="cols"><div class="card grow"><h3>每天的问题<span class="lg"><span><i style="background:var(--f-warn)"></i>知识库没用好</span></span></h3><div class="fig" id="pfig"></div></div>
  <div class="card"><h3>问题最多的条目</h3>${top.map(x => `<div class="job" style="align-items:center"><div style="flex:1;min-width:0">${elink(x.id, x.title || x.id)}<div class="m">${Object.entries(x.types).map(([k, v]) => `${FB[k] ? FB[k][1] : k} ${v}`).join(" · ")}</div></div><a class="ul" data-uprob="${esc(x.id)}">${x.n} 次</a></div>`).join("") || `<div class="job"><div class="m">没有</div></div>`}
  <div class="leg" style="border-top:1px solid var(--line);padding-top:12px;margin-top:4px"><div>${u.days} 天模型花费<b>$${ct.toFixed(2)}</b></div>${[["distill","沉淀"],["feedback","检查条目"],["triage","分诊"],["reverify","复核"],["locate",`后台找原文${u.totals.locate_runs ? ` ${u.totals.locate_runs} 次` : ""}`]].filter(([k]) => c[k]).map(([k, l]) => `<div style="color:var(--mute)">${l}<b style="color:var(--ink2)">$${c[k].toFixed(2)}</b></div>`).join("")}</div></div></div>
  <div class="ftr" style="margin-top:20px">${seg("pf", [["all",`全部 ${n}`], ...Object.keys(FB).filter(k => bt[k]).map(k => [k, `${FB[k][1]} ${bt[k]}`])], S.pf)}${S.pe ? `<button class="btn" data-pe="">${esc(S.pe)} ✕</button>` : ""}</div>
  <div class="card">${P.slice(0, 200).map(p => `<div class="job"><span class="chip ${FB[p.type]?.[0] || ""}" style="margin-top:1px">${FB[p.type]?.[1] || esc(p.type)}</span><div style="flex:1;min-width:0">${elink(p.entry, p.title || p.entry)}${p.n > 1 ? `<span class="cnt-x" title="${p.ss.size} 个会话">×${p.n}</span>` : ""} ${hlink(p.entry)}
    <div class="m">${p.q ? `“${esc(p.q)}”` : ""}${p.type === "wrong" ? ` 提示了 ${(p.hinted || []).map(esc).join("、")}` : ""}${p.type === "missed" ? (p.how === "user" ? " 用户追问知识库之后才用上这条" : " 之后 Agent 自己打开了这条") : ""}${p.reason ? ` ${esc(p.reason)}` : ""}</div>
    ${(p.claims || []).length ? `<div class="m">${p.claims.map(x => "· " + esc(x)).join("<br>")}</div>` : ""}
    <div class="m" style="margin-top:3px"><span class="chip ${FST[p.state][0]}">${FST[p.state][1]}</span> ${esc(p.outcome)}</div></div><span class="r">${esc(when(p.time))}</span></div>`).join("") || `<div class="job"><span class="dot d-FRESH"></span><div class="m">没有</div></div>`}</div>
  <div class="cols"><div class="card"><h3>改错被撤回<span class="lg">AI 自动做的修改，被撤回的</span></h3>${u.undos.slice(0, 30).map(x => `<div class="job"><span class="chip">${esc(x.kind)}</span><div style="flex:1;min-width:0">${x.entry ? elink(x.entry, x.title || x.entry) + " " + hlink(x.entry) : ""}<div class="m">${esc(x.what)}${x.commit ? ` · <code>${esc(x.commit.slice(0, 8))}</code>` : ""}</div></div><span class="r">${esc(when(x.time))}</span></div>`).join("") || `<div class="job"><span class="dot d-FRESH"></span><div class="m">没有</div></div>`}</div>
  <div class="card"><h3>运行出错<span class="lg">hook 出错永远放行，只记在这里</span></h3>${u.fails.slice(0, 30).map(f => `<div class="job"><span class="dot d-UNKNOWN"></span><div style="flex:1;min-width:0"><b>${esc(f.source)}${f.kind ? " · " + esc(f.kind) : ""}</b><div class="m">${esc(f.error)}</div></div><span class="r">${esc(when(f.time))}</span></div>`).join("") || `<div class="job"><span class="dot d-FRESH"></span><div class="m">没有</div></div>`}</div></div></div>`;
  dayChart($("pfig"), u.daily, [["problems", "var(--f-warn)", "问题"]]);
}
// ---------- 效果：知识库帮了多少 ----------
const EFF = {};
async function loadEff(d) {
  if (EFF[d]) return;
  EFF[d] = {loading: true};
  try { EFF[d] = await api("effect?days=" + d); } catch (e) { EFF[d] = {error: e.message}; }
  if (S.view === "obs") render();
}
function effData() {
  const u = EFF[S.ud];
  if (!u) loadEff(S.ud);
  if (!u || u.loading) { V.innerHTML = `<div class="empty">正在读本机的会话记录…（第一次要几秒）</div>`; return null; }
  if (u.error) { V.innerHTML = `<div class="empty">统计失败：${esc(u.error)}</div>`; return null; }
  return u;
}
const fS = s => s >= 3600 ? `${(s / 3600).toFixed(1)} 小时` : s >= 60 ? `${Math.floor(s / 60)} 分${s % 60 >= 1 ? ` ${Math.round(s % 60)} 秒` : ""}` : `${Math.round(s)} 秒`;
const fK = n => n >= 1e4 ? `${(n / 1e4).toFixed(n >= 1e5 ? 0 : 1)} 万` : `${Math.round(n)}`;
const okR = s => s.judged ? Math.round(s.ok / s.judged * 100) : null;
const CONF = {high:["c-ok","可信度高"], mid:["c-acc","可信度中"], low:["","看不出差别"], worse:["c-warn","反而更多"], none:["","没数据"]};
const MET = {explore:["动手前步数", "步", v => Math.round(v)], code:["读代码", "步", v => Math.round(v)], secs:["每问耗时", "", fS], tokens:["每问 token", "", fK], tools:["工具调用", "次", v => Math.round(v)]};
// 折线：rows 是 [{label, …}]，series = [[取值函数, 颜色, 名字, 虚线?]]，mark 是竖线所在的下标
function lineChart(box, rows, series, mark, fmt = v => v, top = 0) {
  const draw = () => { if (!box.isConnected || box.clientWidth < 100) return;
    const W = box.clientWidth, Hh = box.clientHeight, L = 40, R = 10, B = 22, Tp = 10, n = rows.length;
    const all = series.flatMap(s => rows.map(s[0]).filter(v => v != null));
    const mx = top || Math.max(4, Math.ceil(Math.max(...all, 0) * 1.15 / 2) * 2), x = i => L + (n <= 1 ? (W - L - R) / 2 : i * (W - L - R) / (n - 1)), y = v => Tp + (Hh - Tp - B) * (1 - v / mx);
    let g = ""; for (let i = 0; i <= 2; i++) { const v = mx * i / 2; g += `<line x1="${L}" x2="${W - R}" y1="${y(v)}" y2="${y(v)}" stroke="var(--line)"/><text x="${L - 6}" y="${y(v) + 4}" text-anchor="end">${fmt(v)}</text>`; }
    if (mark >= 0 && mark < n) g += `<line x1="${x(mark)}" x2="${x(mark)}" y1="${Tp}" y2="${Hh - B}" stroke="var(--acc)" stroke-dasharray="3 3"/><text x="${x(mark) + (x(mark) > W - 70 ? -4 : 4)}" y="${Hh - B - 6}" text-anchor="${x(mark) > W - 70 ? "end" : "start"}" style="fill:var(--acc)">装知识库</text>`;
    const step = Math.max(1, Math.ceil(n / (W < 520 ? 4 : 8)));
    rows.forEach((r, i) => { if ((n - 1 - i) % step === 0) g += `<text x="${x(i)}" y="${Hh - 6}" text-anchor="${i === n - 1 ? "end" : i === 0 ? "start" : "middle"}">${esc(r.label)}</text>`; });
    series.forEach(s => { const pts = rows.map((r, i) => [i, s[0](r)]).filter(p => p[1] != null);
      g += `<polyline points="${pts.map(p => `${x(p[0]).toFixed(1)},${y(p[1]).toFixed(1)}`).join(" ")}" fill="none" stroke="${s[1]}" stroke-width="1.8" ${s[3] ? `stroke-dasharray="4 3"` : ""} stroke-linejoin="round"/>`;
      pts.forEach(p => { g += `<circle cx="${x(p[0])}" cy="${y(p[1])}" r="2.6" fill="${s[1]}"><title>${esc(rows[p[0]].label)} ${s[2]} ${fmt(p[1])}${rows[p[0]].tip ? " · " + rows[p[0]].tip(s[2]) : ""}</title></circle>`; }); });
    box.innerHTML = `<svg>${g}</svg>`; };
  new ResizeObserver(draw).observe(box);
}
const AB = {};
async function loadAB() {
  if (AB.d || AB.loading) return;
  AB.loading = true;
  try { AB.d = await api("ab"); } catch (e) { AB.d = {error: e.message}; }
  AB.loading = false;
  if (S.view === "obs") render();
}
// 效果页只放对照测试：同一批真实提问，同一个模型、同样只给只读工具，一组带知识库、一组不带，各跑几次。
// 装前装后、用上没用上这类观察数据比的是难度不同的问题，看不出知识库的作用，不放。
const ABM = {tools:["工具调用", v => (Math.round(v * 10) / 10) + " 次"], code:["读代码", v => (Math.round(v * 10) / 10) + " 步"], secs:["耗时", v => fS(v)], tokens:["不含缓存读", v => fK(v)], total_tokens:["总 token", v => fK(v)], cost:["费用", v => "$" + v.toFixed(4)], score:["答对的要点", v => Math.round(v * 100) + "%"]};
const SIG = {better:["c-ok","更好"], worse:["c-warn","更差"], same:["","看不出差别"]};
function obsEff() {
  const u = AB.d; if (!u) { loadAB(); V.innerHTML = `<div class="empty">正在读对照测试结果…</div>`; return; }
  if (u.error) { V.innerHTML = `<div class="empty">读取失败：${esc(u.error)}</div>`; return; }
  if (u.none) { V.innerHTML = `<div class="ov"><div class="hello"><div><h1>还没有对照测试</h1><p>知识库帮了多少，只看同一批题有、无知识库各跑几次的对比：题目一样，差别才是知识库带来的。</p></div></div>
  <div class="card" style="margin-top:22px"><div class="job"><div class="m" style="line-height:1.8">· 题目：${esc(u.path)}，每行一题 <code>{"id":"q01","q":"真实提问","cwd":"仓库目录","points":["要点1","要点2"]}</code>，现在 ${u.questions} 题。挑只读代码和知识库就能答的真实提问，要点按当前代码核实。<br>· 跑：<code>codecairn ab run</code>（默认 Haiku，每题每组 2 次，并行 4 个；只给读文件的工具，不碰线上）。先用 <code>codecairn ab hints</code> 看每题会拿到什么提示。<br>· 跑完这一页显示结果。</div></div></div></div>`; return; }
  const D = Object.fromEntries((u.diffs || []).map(d => [d.metric, d])), K = u.arms.kb, N = u.arms.nokb;
  const pc = d => d.metric === "score" ? `${d.delta >= 0 ? "+" : "−"}${Math.abs(Math.round(d.delta * 100))} 个点` : `${d.delta <= 0 ? "少" : "多"} ${Math.abs(Math.round(d.pct * 100))}%`;
  const good = ["tools", "secs", "total_tokens", "cost", "score"].filter(m => D[m] && D[m].sig === "better").map(m => `${ABM[m][0]}${pc(D[m])}`);
  const bad = ["tools", "secs", "total_tokens", "cost", "score"].filter(m => D[m] && D[m].sig === "worse").map(m => `${ABM[m][0]}${pc(D[m])}`);
  const h1 = good.length ? `同一批题，带知识库：${good.join("，")}` + (bad.length ? `；但${bad.join("，")}` : "") : bad.length ? `同一批题，带知识库反而更差：${bad.join("，")}` : "同一批题，带知识库 vs 不带";
  const sc = !!D.score, total = !!D.total_tokens;
  const metric = total ? "total_tokens" : "tokens";
  const tokenLabel = total ? "总 token" : "token（不含缓存读）";
  const paired = (u.per_q || []).filter(q => q.kb.n && q.nokb.n);
  const regressions = paired.filter(q => q.kb.score < q.nokb.score).length;
  const more = paired.filter(q => q.kb[metric] > q.nokb[metric]).length;
  const p95 = K.p95_secs && N.p95_secs ? ` · P95 耗时 ${fS(N.p95_secs)} → ${fS(K.p95_secs)}` : "";
  const card = m => { const d = D[m]; return d && {l: ABM[m][0], r: `<span class="chip ${SIG[d.sig][0]}">${SIG[d.sig][1]}</span>`, v: ABM[m][1](d.kb), s: `无知识库 ${ABM[m][1](d.nokb)} · <b>${pc(d)}</b>`}; };
  const pq = (u.per_q || []).map(q => { const dd = q.kb.n && q.nokb.n ? q.kb.score - q.nokb.score : null;
    return `<tr><td class="nw">${esc(q.id)}</td><td style="max-width:420px">${esc(q.q.length > 60 ? q.q.slice(0, 60) + "…" : q.q)} ${q.hint_kind === "hit" ? `<span class="chip c-acc">命中条目</span>` : q.hint_kind === "catalog" ? `<span class="chip">只给目录</span>` : `<span class="chip">没提示</span>`}</td><td class="num">${q.nokb.n ? Math.round(q.nokb.tools) : "—"} → ${q.kb.n ? Math.round(q.kb.tools) : "—"}</td><td class="num">${q.nokb.n ? fS(q.nokb.secs) : "—"} → ${q.kb.n ? fS(q.kb.secs) : "—"}</td><td class="num">${q.nokb.n ? fK(q.nokb[metric]) : "—"} → ${q.kb.n ? fK(q.kb[metric]) : "—"}</td>${sc ? `<td class="num">${q.nokb.n ? Math.round(q.nokb.score * 100) + "%" : "—"} → ${q.kb.n ? Math.round(q.kb.score * 100) + "%" : "—"}${dd != null && Math.abs(dd) >= 0.5 ? ` <span style="color:var(${dd > 0 ? "--ok" : "--warn"})">${dd > 0 ? "+" : "−"}${Math.abs(Math.round(dd * 100))}</span>` : ""}</td>` : ""}</tr>`; }).join("");
  const errs = (u.runs || []).filter(r => r.error).length;
  V.innerHTML = `<div class="ov"><div class="hello"><div><h1>${esc(h1)}</h1><p>${u.questions} 道题 × 每组 ${u.reps} 次 · ${esc(u.model)} · ${esc(when(u.time))} · ${u.shared_steer ? "两组相同引导" : "未记录共用引导"}${u.embedding_model ? " · "+esc(u.embedding_model) : ""}${u.jev_enabled ? " · Jev 已启用" : ""}</p><p>${paired.length} 道可配对 · ${more} 道增加 token · ${regressions} 道得分下降${p95}${errs ? " · "+errs+" 次失败" : ""}</p><p>${total ? "总 token 含缓存读取。下方各项按题配对取平均。" : "此结果未记录缓存读取，只能比较非缓存读 token。"}</p></div></div>
  ${stats(["tools", "code", "secs", "tokens", "total_tokens", "cost", "score"].map(card).filter(Boolean))}
  <div class="card" style="overflow-x:auto"><h3>两组中位数</h3><table class="log wide"><thead><tr><th></th><th class="num">工具调用</th><th class="num">读代码</th><th class="num">耗时</th><th class="num">${tokenLabel}</th><th class="num">费用</th>${sc ? `<th class="num">答对要点（平均）</th><th class="num">要点全中</th><th class="num">和要点矛盾</th>` : ""}<th class="num">总费用</th></tr></thead><tbody>${[["无知识库", N], ["<b>有知识库</b>", K]].map(([n, a]) => `<tr><td class="nw">${n}</td><td class="num">${Math.round(a.tools)}</td><td class="num">${Math.round(a.code)}</td><td class="num">${fS(a.secs)}</td><td class="num">${fK(a[metric])}</td><td class="num">$${a.cost.toFixed(4)}</td>${sc ? `<td class="num">${Math.round(a.score * 100)}%</td><td class="num">${a.full}</td><td class="num">${a.contra}</td>` : ""}<td class="num">$${a.total_cost.toFixed(2)}</td></tr>`).join("")}</tbody></table></div>
  <div class="card" style="overflow-x:auto"><h3>逐题</h3><table class="log wide"><thead><tr><th></th><th>提问</th><th class="num">工具调用</th><th class="num">耗时</th><th class="num">${tokenLabel}</th>${sc ? `<th class="num">答对要点</th>` : ""}</tr></thead><tbody>${pq}</tbody></table></div>
  </div>`;
}
const NX = {ok:["c-ok","解决"], fix:["c-warn","被纠正"], stop:["c-bad","打断"]};
function obsSes() {
  const u = effData(); if (!u) return;
  const win = seg("ud", [["7","7 天"],["30","30 天"],["90","90 天"]], S.ud), all = u.sessions || [];
  const kbS = all.filter(s => s.kb), L = S.ef === "kb" ? kbS : S.ef === "nokb" ? all.filter(s => !s.kb) : all;
  const qs = all.flatMap(s => s.qs), jq = f => { const x = qs.filter(f), j = x.filter(q => q.next); return [j.length ? Math.round(j.filter(q => q.next === "ok").length / j.length * 100) : null, x.length]; };
  const K = [["会话", all.length, "个", `${kbS.length} 个用上了知识库`], ["提问", qs.length, "次", `每个会话 ${all.length ? (qs.length / all.length).toFixed(1) : 0} 次`]];
  const sr = s => s.judged ? Math.round(s.ok / s.judged * 100) : null;
  const qrow = q => { const tag = q.kb === "used" ? `<span class="chip c-ok">用上</span>` : q.kb === "hinted" ? `<span class="chip c-acc">提示了</span>` : q.group === "related" ? `<span class="chip c-warn">同类没用上</span>` : `<span class="chip">无关</span>`;
    const ids = (q.ids && q.ids.length ? q.ids : q.would || []).slice(0, 3);
    return `<div class="job"><span class="r" style="min-width:86px;text-align:left">${esc(when(q.time))}</span>${tag}<div style="flex:1;min-width:0"><div>${esc(q.q)}</div><div class="m">${ids.map(id => elink(id)).join("、")}${ids.length ? " · " : ""}动手前 ${q.explore} 步（读代码 ${q.code || 0}、查询 ${q.query || 0}${q.kb_steps ? `、读条目 ${q.kb_steps}` : ""}） · 工具 ${q.tools} 次 · ${fS(q.secs)} · ${fK(q.tokens)} token</div>${q.next === "fix" && q.next_q ? `<div class="m" style="color:var(--warn)">下一句：“${esc(q.next_q)}”</div>` : ""}</div>${q.next ? `<span class="chip ${NX[q.next][0]}">${NX[q.next][1]}</span>` : `<span class="chip" title="会话最后一问，没有下一句">—</span>`}</div>`; };
  V.innerHTML = `<div class="ov"><div class="hello"><div><h1>${u.days} 天 ${all.length} 个会话、${qs.length} 次提问</h1><p>每个会话的明细，不做对比（真实会话里每个问题难度不同，比不出知识库的作用，效果看“效果”页的对照测试）。每次提问从你发出那句话算到下一句之前；下一句是“不对、还是不行、撤回”这类话算被纠正，按了停止算打断。点一行看这个会话的每次提问。只列知识库登记过的项目目录里的会话，不含在知识库目录里改条目的会话。</p></div>${win}</div>
  ${stats(K.map(([l, v, u, t, g]) => ({l, v, u, s: esc(t), g})))}
  <div class="ftr" style="margin-top:20px">${seg("ef", [["all",`全部 ${all.length}`],["kb",`用上知识库 ${kbS.length}`],["nokb",`没用上 ${all.length - kbS.length}`]], S.ef)}</div>
  <div class="card" style="overflow-x:auto"><table class="log wide"><thead><tr><th>开始</th><th>项目</th><th class="num">提问</th><th class="num">用上知识库</th><th class="num">一次解决</th><th class="num">工具调用</th><th class="num">token</th><th class="num">耗时</th></tr></thead><tbody>${L.slice(0, 200).map(s => `<tr data-srow="${esc(s.id)}"><td class="t">${esc(when(s.start))}</td><td class="nw">${esc(s.repo)}${s.period === "before" ? ` <span class="chip">装之前</span>` : ""}</td><td class="num">${s.n}</td><td class="num">${s.kb ? `<span style="color:var(--ok)">${s.kb}</span>` : ""}</td><td class="num">${sr(s) != null ? `<span style="color:var(${sr(s) >= 80 ? "--ok" : sr(s) >= 50 ? "--ink2" : "--warn"})">${sr(s)}%</span> <span class="mute">${s.ok}/${s.judged}</span>` : `<span class="mute">—</span>`}</td><td class="num">${s.tools}</td><td class="num">${fK(s.tokens)}</td><td class="num">${fS(s.secs)}</td></tr>${S.sx === s.id ? `<tr class="ex"><td colspan="8" style="padding:4px 0">${s.qs.map(qrow).join("")}</td></tr>` : ""}`).join("") || `<tr><td colspan="8" class="mute">没有会话记录</td></tr>`}</tbody></table></div></div>`;
}
function obsSum() {
  const o = S.data.obs, H = o.hourly;
  const calls = H.reduce((a, x) => a + x.hit + x.miss, 0), hits = H.reduce((a, x) => a + x.hit, 0);
  const cost7 = o.daily_cost.slice(-7).reduce((a, d) => a + d.cost_usd, 0);
  const errs24 = o.errors.filter(e => Date.now() - new Date(e.time) < 864e5).length;
  const K = [["提示判断", "24 小时", calls, "次", H.map(x => [x.hit + x.miss, `${x.hour} ${x.hit + x.miss} 次`])], ["有条目被提示", "24 小时", calls ? Math.round(hits / calls * 100) : 0, "%", H.map(x => [x.hit, `${x.hour} ${x.hit} 次`])], ["hook 报错", "24 小时", errs24, "次"], ["沉淀花费", "7 天", "$" + cost7.toFixed(2), "", o.daily_cost.slice(-7).map(d => [d.cost_usd, `${d.day.slice(5).replace("-", "/")} $${d.cost_usd.toFixed(2)}`])]];
  const last = o.runs[0];
  V.innerHTML = `<div class="ov"><div class="hello"><div><h1>${errs24 ? `最近 24 小时 hook 报错 ${errs24} 次` : "运行正常"}</h1><p>${last ? `上次沉淀 ${esc(when(last.time))}：${last.sources} 个来源，${last.items} 条候选，$${last.cost_usd.toFixed(4)}` : "还没有沉淀记录"}</p></div></div>
  ${stats(K.map(([l, w, v, u, g]) => ({l, v, u, r: `<span class="mute">${w}</span>`, g: g ? ticks(g) : ""})))}
  <div class="card"><h3>每小时的提示判断<span class="lg"><span><i style="background:var(--f-acc)"></i>提示了条目</span><span><i style="background:var(--f-none)"></i>没提示（范围外被拦下或本会话已提示）</span></span></h3><div class="fig" id="fig"></div></div>
  <div class="card"><h3>最近报错<span class="lg">hook 出错永远放行，只记在这里</span></h3>${o.errors.slice(0, 10).map(e => `<div class="job"><span class="dot d-UNKNOWN"></span><div style="flex:1"><b>${esc(e.kind)}</b><div class="m">${esc(e.error)}</div></div><span class="r">${esc(when(e.time))}</span></div>`).join("") || `<div class="job"><span class="dot d-FRESH"></span><div class="m">没有报错</div></div>`}</div></div>`;
  const box = $("fig");
  const draw = () => { if (!box.isConnected || box.clientWidth < 100 || box.clientHeight < 60) return; const W = box.clientWidth, Hh = box.clientHeight, L = 30, B = 22, Tp = 8, n = H.length, mx = axisMax(Math.max(...H.map(x => x.hit + x.miss))), bw = (W - L) / n, y = v => Tp + (Hh - Tp - B) * (1 - v / mx);
    let g = ""; for (let i = 0; i <= 2; i++) { const v = mx * i / 2; g += `<line x1="${L}" x2="${W}" y1="${y(v)}" y2="${y(v)}" stroke="var(--line)"/><text x="${L - 6}" y="${y(v) + 4}" text-anchor="end">${v}</text>`; }
    H.forEach((x, i) => { const X = L + i * bw + bw * .18, w = bw * .64; g += `<rect x="${X}" y="${y(x.hit + x.miss)}" width="${w}" height="${y(x.hit) - y(x.hit + x.miss)}" fill="var(--f-none)" rx="2"><title>${x.hour} 没提示 ${x.miss}</title></rect><rect x="${X}" y="${y(x.hit)}" width="${w}" height="${y(0) - y(x.hit)}" fill="var(--f-acc)" rx="2"><title>${x.hour} 提示了 ${x.hit}</title></rect>`; if (i % (W < 520 ? 6 : 3) === 0) g += `<text x="${X + w / 2}" y="${Hh - 6}" text-anchor="middle">${x.hour}</text>`; });
    box.innerHTML = `<svg>${g}</svg>`; };
  new ResizeObserver(draw).observe(box);
}
function obsRoute() {
  const o = S.data.obs, EV = {prompt:"提问", tool:"读写代码", open:"打开条目", locate:"后台找原文"};
  const L = o.route.filter(r => S.rf === "all" || (S.rf === "miss" ? r.event === "prompt" && !(r.ids || []).length && !r.out_of_scope : S.rf === "blocked" ? r.out_of_scope : (r.ids || []).length));
  V.innerHTML = `<div class="ov"><div class="hello"><div><h1>每一次提示是怎么决定的</h1><p>最近 200 条记录。点一行看各条目的分数。</p></div></div>
  <div class="ftr">${seg("rf", [["all","全部"],["hit","提示了"],["blocked","范围外被拦下"]], S.rf)}</div>
  <div class="card" style="overflow-x:auto"><table class="log"><thead><tr><th>时间</th><th>事件</th><th>目录</th><th>提示的条目</th></tr></thead><tbody>${L.map((r, i) => `<tr data-ri="${i}"><td class="t">${esc(when(r.time))}</td><td><span class="chip">${esc(EV[r.event] || r.event)}</span></td><td class="qq"><code>${esc((r.cwd || "").replace(/^.*\/([^/]+\/[^/]+)$/, "…/$1"))}</code></td><td>${(r.ids || []).map(id => `<span class="sc">${esc(id)}${r.scores && r.scores[id] != null ? `<b>${r.scores[id]}</b>` : ""}</span>`).join("") || `<span style="color:var(--mute)">无</span>`}${r.skipped_seen ? `<div style="color:var(--mute);font-size:12px">本会话提示过 ${r.skipped_seen} 条，跳过</div>` : ""}${r.out_of_scope ? `<div style="color:var(--acc);font-size:12px">范围外被拦下：${Object.keys(r.out_of_scope).map(esc).join("、")}</div>` : ""}</td></tr>${S.ri === i ? `<tr class="ex"><td colspan="4"><div class="why">${Object.entries(r.scores || {}).map(([k, v]) => `<div><code>${esc(k)}</code>：${v} 分${(r.ids || []).includes(k) ? "，已提示" : "，没提示（去重或不在前几名）"}</div>`).join("") || "<div>没有分数记录</div>"}${Object.entries(r.out_of_scope || {}).map(([k, v]) => `<div><code>${esc(k)}</code>：${v} 分，锚定的仓库不含当前目录，没提示</div>`).join("")}<div class="m">会话 ${esc(r.session_id || "")}</div></div></td></tr>` : ""}`).join("") || `<tr><td colspan="4" style="color:var(--mute)">没有记录</td></tr>`}</tbody></table></div></div>`;
}
const kt = n => n >= 1e6 ? (n / 1e6).toFixed(1) + "M" : n >= 1e3 ? (n / 1e3).toFixed(1) + "k" : String(n || 0);
// 排队等 AI 处理的有多少、什么时候处理、按每天 usd 的上限几天能清完（usd 为 0 是不限）
function queueText(usd) {
  const t = S.data.obs.triage, n = t.pending, m = t.stale, tm = t.timer;
  if (!n && !m) return "现在没有排队的候选和过期条目。";
  const head = `现在排队的有 ${[n && `${n} 条候选`, m && `${m} 条过期条目`].filter(Boolean).join("、")}。`;
  if (!tm) return head + "没有装会调模型的定时任务，不会自动处理：运行 codecairn schedule install --distill。";
  const when = usd > 0 && t.today >= usd ? `今天已经花了 $${t.today.toFixed(2)}，到了每天 $${usd} 的上限，明天接着处理` : tm.hourly ? `每小时处理一批，下一批在 ${nextRun(tm.at)}` : `每天 ${tm.at} 处理一次（重新运行 codecairn schedule install --time ${tm.at} --distill 改成每小时一次）`;
  if ((n && !t.per_item) || (m && !t.per_stale)) return `${head}${when}。最近 7 天的花费记录不够，估不出几天能处理完。`;
  const all = n * t.per_item + m * t.per_stale, days = usd > 0 ? Math.ceil(all / usd) : 1;
  return `${head}${when}。按最近 7 天的平均花费，处理完现在这些约 $${all.toFixed(2)}，${days > 1 ? `每天最多 $${usd} 至少要 ${days} 天` : "一天内能处理完"}；每天新增的另算。`;
}
// 每小时一次的定时任务下一次触发的时间：at 的分钟数
function nextRun(at) {
  const d = new Date(), now = +d;
  d.setMinutes(+at.split(":")[1], 0, 0);
  if (+d <= now) d.setHours(d.getHours() + 1);
  return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
}
function limitCard() {
  const t = S.data.obs.triage, rw = S.rw, d = S.usd?.ws === S.ws ? S.usd.v : t.max_usd_per_day; // 没保存的输入先留着：后台一更新页面会重画
  return `<div class="card"><h3>每天花费上限<span class="lg">${t.mode === "off" ? "自动分诊关着（triage.mode: off）" : `分诊和过期条目复核、所有知识库合计，今天已花 $${t.today.toFixed(2)}`}</span></h3><div class="mform">
    <label for="tUsd">每天最多花（美元）<small>填 0 不限</small></label><div>${rw ? `<form class="mrow" id="tForm"><input id="tUsd" type="number" min="0" max="1000" step="any" required value="${esc(d)}" style="flex:0 1 140px"><button class="btn pri">保存</button></form>` : `<div class="mrow" style="padding-top:6px"><b>${t.max_usd_per_day ? "$" + t.max_usd_per_day : "不限"}</b><small style="color:var(--mute)">在终端里运行 <code>codecairn ui</code> 打开的页面才能改</small></div>`}
      <p id="tHint" style="margin:0;color:var(--ink2);font-size:13px">${queueText(+d)}</p>
      <p style="margin:6px 0 0;color:var(--mute);font-size:12px">到上限时正在处理的那条会做完，所以可能超一点；复核一条最多约 $1。两样都在排队时，分诊最多用一半。Agent 记忆核对也用这个数，单独算。沉淀等其他步骤不算在内。存在 <code>${esc(t.config)}</code>。</p></div>
    </div>${t.max_items > 0 ? `<div class="note" style="margin:0 16px 16px">${ic("alert")}<span style="flex:1">配置里还写着 <code>triage.max_items: ${t.max_items}</code>，每次处理到 ${t.max_items} 条也会停，哪个先到算哪个。</span>${rw ? abtn("去掉条数上限", "", "triage-limit", {max_items: 0}) : ""}</div>` : ""}</div>`;
}
function obsDistill() {
  const o = S.data.obs, days = o.daily_cost, mx = Math.max(...days.map(d => d.cost_usd), 0.0001), tot = days.reduce((a, d) => a + d.cost_usd, 0);
  const B = o.monthly_budget, sp = o.month_spent, proj = o.day_of_month ? sp / o.day_of_month * o.days_in_month : sp;
  const pct = v => Math.min(100, v / B * 100).toFixed(1);
  const budget = B > 0
    ? `<div class="card" style="margin-top:20px;padding:0 16px 16px"><h3 style="margin:0 -16px">本月额度<span class="lg">${o.on_budget_exceeded === "warn" ? "超过后只提醒" : "到上限后暂停沉淀到下个月"}</span></h3>
      <div class="meter"><i class="pj" style="width:${pct(proj)}%"></i><i style="width:${pct(sp)}%;${sp >= B ? "background:var(--bad)" : ""}"></i></div>
      <div class="leg" style="padding:6px 0 0"><div>已花<b>$${sp.toFixed(2)}</b></div><div>上限<b>$${B.toFixed(2)}</b></div><div>按现在的速度月底<b style="${proj > B ? "color:var(--bad)" : ""}">$${proj.toFixed(2)}</b></div></div>
      ${sp >= B ? `<div class="note" style="margin-top:12px">${ic("alert")}<span>${o.on_budget_exceeded === "warn" ? "已超过本月上限，沉淀照常进行" : "已到本月上限，沉淀暂停到下个月"}</span></div>` : proj > B ? `<div class="note" style="margin-top:12px">${ic("alert")}<span>照这个速度，月底前会到上限</span></div>` : ""}</div>`
    : `<div class="card"><h3>本月额度<span class="lg">没设上限</span></h3><p style="padding:12px 16px 14px;margin:0;color:var(--mute);font-size:13px">本月已花 $${sp.toFixed(2)}。要设上限，在 codecairn.yml 里加 <code>distill.monthly_budget_usd: 5</code>（到上限默认暂停沉淀，<code>on_budget_exceeded: warn</code> 改成只提醒）。</p></div>`;
  const tk = o.has_tokens;
  const typing = document.activeElement?.id === "tUsd";
  V.innerHTML = `<div class="ov"><div class="hello"><div><h1>14 天沉淀花费 $${tot.toFixed(2)}</h1><p>模型 ${esc(o.model)} · 单次调用上限 $${esc(o.budget_per_call)}${tk ? "" : " · 旧的沉淀记录没有 token 数，升级后的运行才有"}</p></div></div>
  ${limitCard()}
  ${budget}
  <div class="cols"><div class="card"><h3>每次运行</h3><div style="overflow-x:auto"><table class="log wide"><thead><tr><th>时间</th><th class="num">来源</th><th class="num">候选</th>${tk ? `<th class="num">输入</th><th class="num">输出</th><th class="num">缓存读</th>` : ""}<th class="num">花费</th></tr></thead><tbody>${o.runs.slice(0, 30).map(r => `<tr><td class="t">${esc(when(r.time))}</td><td class="num">${r.sources}</td><td class="num">${r.items}</td>${tk ? `<td class="num mono">${kt(r.input_tokens)}</td><td class="num mono">${kt(r.output_tokens)}</td><td class="num mono">${kt(r.cache_read_input_tokens)}</td>` : ""}<td class="num mono">$${r.cost_usd.toFixed(4)}</td></tr>`).join("") || `<tr><td colspan="7" style="color:var(--mute)">还没有沉淀记录</td></tr>`}</tbody></table></div></div>
  <div class="card"><h3>每日花费 · USD</h3><div class="costs">${days.map((d, i) => `<div><em>${d.cost_usd ? d.cost_usd.toFixed(2) : ""}</em><span style="height:${d.cost_usd / mx * 70}%"></span><small>${(days.length - 1 - i) % 2 ? "&nbsp;" : d.day.slice(5).replace("-", "/")}</small></div>`).join("")}</div><div class="leg" style="padding-top:14px"><div>平均每条候选<b>${(() => { const it = o.runs.reduce((a, r) => a + r.items, 0), c = o.runs.reduce((a, r) => a + r.cost_usd, 0); return it ? "$" + (c / it).toFixed(4) : "—"; })()}</b></div></div></div></div></div>`;
  const f = $("tForm"), i = $("tUsd"); if (!f) return;
  if (typing) i.focus();
  i.oninput = () => { if (i.value === "" || !i.validity.valid) return; S.usd = {ws: S.ws, v: i.value}; $("tHint").textContent = queueText(+i.value); };
  f.onsubmit = ev => { ev.preventDefault(); S.usd = null; act("triage-limit", {max_usd_per_day: +i.value}); };
}
// ---------- 模型 ----------
// 按服务商配置（参考 Cherry Studio、LobeChat）：左边选服务商，右边填地址和密钥、从服务商拉模型列表挑模型。
// 每一块单独保存。密钥只进不出：页面只看得到从哪来和末 4 位。
function isUsed(name) { const m = S.data.models || {}; return [m.distill?.model, m.distill?.judge_model, ...(m.bench || [])].includes(name); }
function missingUsed() { return (S.data.models?.choices || []).filter(c => !c.ready && isUsed(c.name)); }
function provState(p) {
  if (p.key_source === "none") return p.enabled.length ? [`c-ok`, `${p.enabled.length} 个模型`] : ["", "不需要密钥"];
  if (!p.key_source) return p.enabled.length ? ["c-warn", "缺密钥"] : ["", "未配置"];
  return p.enabled.length ? ["c-ok", `${p.enabled.length} 个模型`] : ["c-acc", "有密钥，还没选模型"];
}
function price(pr) { return pr && (pr.input || pr.output) ? `$${pr.input} / $${pr.output}` : `<span style="color:var(--mute)">价格未知</span>`; }
async function call(name, body) {
  const r = await fetch(`/api/act/${name}${S.ws ? "?ws=" + encodeURIComponent(S.ws) : ""}`, {method: "POST", headers: {"Content-Type": "application/json", "X-Codecairn-Token": TOKEN}, body: JSON.stringify(body)});
  const j = await r.json().catch(() => ({error: r.statusText}));
  if (!r.ok) throw new Error(j.error || r.statusText);
  return j;
}
function models() {
  const M = S.data.models, rw = S.rw, dis = rw ? "" : "disabled", P = M.providers;
  if (!S.prov || (S.prov !== "+" && !P.find(p => p.id === S.prov))) S.prov = (P.find(p => p.enabled.length || (p.key_source && p.key_source !== "none")) || P[0]).id;
  const C = M.choices, groups = [...new Set(C.map(c => c.group))];
  const opt = (cur, empty) => `<option value="">${esc(empty)}</option>` + groups.map(g => `<optgroup label="${esc(g)}">${C.filter(c => c.group === g).map(c => `<option value="${esc(c.name)}" ${c.name === cur ? "selected" : ""}>${esc(c.name)}${c.ready ? "" : "（" + esc(c.why) + "）"}</option>`).join("")}</optgroup>`).join("")
    + (cur && !C.find(c => c.name === cur) ? `<option value="${esc(cur)}" selected>${esc(cur)}（找不到）</option>` : "");
  const d = M.distill, miss = missingUsed();
  const benchList = C.filter(c => c.ready || M.bench.includes(c.name));
  top("模型", "服务商、密钥，沉淀和评测用哪个模型");
  V.innerHTML = `<div class="ov"><div class="hello"><div><h1>${miss.length ? `${miss.length} 个选中的模型还缺密钥` : "模型"}</h1><p>先在下面选一个服务商，填密钥，再从它的模型列表里挑模型。服务商和选择存在 <code>${esc(M.personal)}</code>，密钥存在${esc(M.store)}，都不在知识库里、不进 git。设了同名环境变量时环境变量优先。</p></div></div>
  ${rw ? "" : `<div class="note" style="margin-top:16px">${ic("alert")}<span>这个页面是只读的：在终端里运行 <code>codecairn ui</code> 打开的页面才能改模型和密钥。</span></div>`}
  ${M.warn ? `<div class="note" style="margin-top:16px">${ic("alert")}<span>${esc(M.warn)}</span></div>` : ""}
  <div class="card pv" style="margin-top:20px"><div class="pvl">${P.map(p => { const [c, t] = provState(p); return `<button class="pvi ${p.id === S.prov ? "on" : ""}" data-prov="${esc(p.id)}"><b>${esc(p.name)}</b><span class="chip ${c}">${t}</span></button>`; }).join("")}
    ${rw ? `<button class="pvi add ${S.prov === "+" ? "on" : ""}" data-prov="+">${ic("plus")}<b>添加服务商</b></button>` : ""}</div>
    <div class="pvd">${S.prov === "+" ? provNew() : provDetail(P.find(p => p.id === S.prov), rw)}</div></div>
  <div class="card"><h3>用哪个模型<span class="lg">从上面启用的模型里选</span></h3><div class="mform">
    <label>沉淀：抽候选事实<small>每天从会话里抽，调用多，便宜模型就够${d.kb_model ? `；知识库配置写的是 ${esc(d.kb_model)}` : ""}</small></label><select id="mDistill" ${dis}>${opt(d.personal_model, "跟知识库配置（" + (d.kb_model || "haiku") + "）")}</select>
    <label>沉淀：判断新信息还是冲突<small>要读条目全文找矛盾，可以单独用强一点的模型</small></label><select id="mJudge" ${dis}>${opt(d.personal_judge_model, d.kb_judge_model ? "跟知识库配置（" + d.kb_judge_model + "）" : "和抽取用同一个")}</select>
    <label>答题评测默认比较<small><code>codecairn bench</code> 不写 --models 时用这些</small></label><div class="mchk">${benchList.map(c => `<label title="${esc(c.group)}"><input type="checkbox" class="mBench" value="${esc(c.name)}" ${M.bench.includes(c.name) ? "checked" : ""} ${dis}>${esc(c.name)}</label>`).join("") || `<span style="color:var(--mute)">还没有可用的模型</span>`}</div>
    ${rw ? `<div></div><div><button class="btn pri" data-mact="choose">保存选择</button></div>` : ""}
  </div></div></div>`;
  const f = $("fq"); if (f) f.oninput = () => { const q = f.value.trim().toLowerCase(); V.querySelectorAll(".fm").forEach(x => x.style.display = !q || x.dataset.id.toLowerCase().includes(q) ? "" : "none"); };
  const ni = $("npId"); if (ni) ni.oninput = () => { $("npKey").textContent = ni.value ? ni.value.toUpperCase().replace(/-/g, "_") + "_API_KEY" : "…_API_KEY"; };
}
function provDetail(p, rw) {
  const dis = rw ? "" : "disabled", F = (S.fetched || {})[p.id], en = new Set(p.models || []);
  const key = p.key_source === "none" ? `<span class="chip">不需要密钥</span>`
    : p.key_source === "env" ? `<span class="chip c-ok">环境变量 ${esc(p.key_hint)}</span> <small style="color:var(--mute)">用的是 <code>${esc(p.key_env)}</code>，要换请改环境变量</small>`
    : p.key_source ? `<span class="chip c-ok">已保存 ${esc(p.key_hint)}</span>` : `<span class="chip c-warn">还没有密钥</span>`;
  const canKey = rw && p.key_source !== "none" && p.key_source !== "env";
  return `<div class="pvh"><div><h2>${esc(p.name)}</h2><small class="mono">${esc(p.id)}${p.site ? ` · <a href="${esc(p.site)}" target="_blank" rel="noopener noreferrer">去拿密钥 ↗</a>` : ""}</small></div>
    ${rw && !p.builtin ? `<button class="btn dang" data-act="provider-remove" data-body="${esc(JSON.stringify({id: p.id}))}" data-confirm="确定删除？">删除服务商</button>` : ""}</div>
  <div class="mform">
    <label>API 密钥<small>只给这个服务商用，存为 <code>${esc(p.key_env || "—")}</code></small></label>
    <div><div class="mrow">${key}</div>${canKey ? `<div class="mrow"><input id="pKey" type="password" autocomplete="off" spellcheck="false" placeholder="${p.key_source ? "换一个密钥" : "粘贴密钥"}"><button class="btn pri" data-mact="key" data-env="${esc(p.key_env)}">保存</button>${p.key_source ? `<button class="btn dang" data-act="model-key" data-body="${esc(JSON.stringify({name: p.key_env, delete: true}))}" data-confirm="确定删除？">删除</button>` : ""}</div>` : ""}
      ${rw && p.key_source ? `<div class="mrow"><button class="btn" data-mact="check" data-id="${esc(p.id)}">检查连通</button><small style="color:var(--mute)">拉一次模型列表，不花 token</small></div>` : ""}</div>
    <label>API 地址<small>${p.builtin ? `默认 <code>${esc(p.default_base_url)}</code>` : "服务商文档里的 base URL"}</small></label>
    <div><div class="mrow"><select id="pApi" ${dis} style="width:auto;flex:none"><option value="anthropic" ${p.api === "anthropic" ? "selected" : ""}>Anthropic 兼容</option><option value="openai" ${p.api === "openai" ? "selected" : ""}>OpenAI 兼容</option></select><input id="pBase" value="${esc(p.base_url)}" ${dis} autocomplete="off" spellcheck="false"></div>
      ${rw ? `<div class="mrow"><button class="btn" data-mact="base" data-id="${esc(p.id)}">保存地址</button>${p.overrides ? `<button class="btn" data-mact="reset" data-id="${esc(p.id)}">恢复默认</button>` : ""}<small style="color:var(--mute)">${p.api === "anthropic" ? "请求发到 地址/v1/messages" : "请求发到 地址/chat/completions"}</small></div>` : ""}</div>
  </div>
  <div class="pvm"><div class="pvmh"><b>模型</b><span class="lg">${p.enabled.length ? `启用了 ${p.enabled.length} 个` : "还没启用模型"}</span><div class="sp"></div>${rw ? `<button class="btn ${p.enabled.length ? "" : "pri"}" data-mact="fetch" data-id="${esc(p.id)}" ${p.key_source ? "" : "disabled title=\"先填密钥\""}>${ic("refresh")}${F ? "重新获取" : "获取模型列表"}</button>` : ""}</div>
    ${p.enabled.map(m => `<div class="pmr"><span class="mono">${esc(m.id)}</span>${m.used ? `<span class="chip c-acc">在用</span>` : ""}<div class="sp"></div><small>${price(m.price)}</small>
      ${rw ? `<button class="btn" data-mact="test" data-name="${esc(p.id + "/" + m.id)}">测试</button><button class="btn dang" data-act="provider-model" data-body="${esc(JSON.stringify({id: p.id, model_id: m.id, delete: true}))}">停用</button>` : ""}</div>`).join("")}
    ${F && F.error ? `<div class="note" style="margin:10px 0 0">${ic("alert")}<span>${esc(F.error)}</span></div>` : ""}
    ${F && F.list ? `<div class="fl"><div class="mrow"><input id="fq" placeholder="在 ${F.list.length} 个模型里搜" autocomplete="off" spellcheck="false"></div><div class="flb">${F.list.map(m => `<div class="fm" data-id="${esc(m.id)}"><span class="mono">${esc(m.id)}</span>${m.name ? `<small>${esc(m.name)}</small>` : ""}<div class="sp"></div>${en.has(m.id) ? `<span class="chip c-ok">已启用</span>` : `<button class="btn" data-act="provider-model" data-body="${esc(JSON.stringify({id: p.id, model_id: m.id}))}">${ic("plus")}启用</button>`}</div>`).join("")}</div></div>` : ""}
    ${rw ? `<div class="mrow" style="margin-top:12px"><input id="pModel" placeholder="手动填模型 ID，比如 ${esc(p.id.startsWith("minimax") ? "MiniMax-M3" : p.id === "deepseek" ? "deepseek-flash" : "模型 ID")}" autocomplete="off" spellcheck="false"><button class="btn" data-mact="addm" data-id="${esc(p.id)}">${ic("plus")}添加</button></div>` : ""}
    <p style="color:var(--mute);font-size:12.5px;margin:10px 0 0">“测试”会用这个模型发一个很小的请求（几十个 token）。没有价格的模型只记 token 数，不算钱；价格可以在 <code>${esc(S.data.models.personal)}</code> 的 prices 里补。</p></div>`;
}
function provNew() {
  return `<div class="pvh"><div><h2>添加服务商</h2><small>OpenAI 或 Anthropic 兼容的接口都行：智谱、火山方舟、硅基流动、自建的中转……</small></div></div>
  <div class="mform">
    <label>ID<small>小写字母、数字和 -，模型会写成 ID/模型</small></label><input id="npId" placeholder="siliconflow" autocomplete="off" spellcheck="false">
    <label>名字</label><input id="npName" placeholder="硅基流动" autocomplete="off">
    <label>接口格式</label><select id="npApi"><option value="openai">OpenAI 兼容（/chat/completions）</option><option value="anthropic">Anthropic 兼容（/v1/messages）</option></select>
    <label>API 地址</label><input id="npBase" placeholder="https://api.siliconflow.cn/v1" autocomplete="off" spellcheck="false">
    <label>密钥名<small>自动生成，下一步填密钥</small></label><div class="mrow"><code id="npKey">…_API_KEY</code></div>
    <div></div><div><button class="btn pri" data-mact="newp">添加</button></div>
  </div>`;
}
async function modelAct(b) {
  const t = b.dataset.mact, id = b.dataset.id;
  if (t === "choose") return act("model-choose", {distill: $("mDistill").value, judge: $("mJudge").value, bench: [...V.querySelectorAll(".mBench:checked")].map(x => x.value)});
  if (t === "key") { const inp = $("pKey"), v = inp.value.trim(); if (!v) { toast("先粘贴密钥"); inp.focus(); return; } inp.value = ""; return act("model-key", {name: b.dataset.env, key: v}); }
  if (t === "check") { toast("正在检查…", 20000); return act("provider-check", {id}, null, 8000); }
  if (t === "test") { toast("正在测试 " + b.dataset.name + "…", 20000); return act("model-test", {name: b.dataset.name}, null, 8000); }
  if (t === "base") return act("provider-save", {id, api: $("pApi").value, base_url: $("pBase").value.trim()});
  if (t === "reset") return act("provider-save", {id, base_url: ""});
  if (t === "addm") { const v = $("pModel").value.trim(); if (!v) { toast("先填模型 ID"); $("pModel").focus(); return; } return act("provider-model", {id, model_id: v}); }
  if (t === "newp") { const nid = $("npId").value.trim(); await act("provider-save", {new: true, id: nid, label: $("npName").value.trim(), api: $("npApi").value, base_url: $("npBase").value.trim()}); if (S.data.models.providers.find(p => p.id === nid)) { S.prov = nid; render(); } return; }
  if (t === "fetch") {
    b.disabled = true; b.innerHTML = ic("refresh") + "正在获取…";
    S.fetched = S.fetched || {};
    try { const j = await call("provider-models", {id}); S.fetched[id] = {list: j.models}; }
    catch (e) { S.fetched[id] = {error: e.message}; }
    render();
  }
}

// ---------- 渲染、交互 ----------
const views = {overview, inbox, entries, pack, graph, changes, lint, obs, models};
const HASRP = () => ["overview", "pack"].includes(S.view) || (S.view === "entries" && !!S.arg && !!findEntry(S.arg));
const wideRP = () => innerWidth > 1100; // 窄屏时右栏接在正文后面
function layout() {
  APP.classList.toggle("nol", !S.lo); APP.classList.toggle("nor", !(HASRP() && (S.ro || !wideRP())));
  APP.classList.toggle("page-" + "graph", S.view === "graph");
  APP.style.setProperty("--lw", S.lw + "px"); APP.style.setProperty("--rw", S.rw2 + "px");
  $("rToggle").hidden = !HASRP();
  $("rToggle").setAttribute("aria-pressed", S.ro); $("lToggle").setAttribute("aria-pressed", S.lo);
}
function render() {
  if (!S.data.ov) return;
  const at = S.tabs[S.cur]?.h, y = V.scrollTop;
  syncTab(); hidePv();
  layout(); ribbon(); tree(); tabs(); status();
  if (!HASRP()) RP.innerHTML = "";
  views[S.view]();
  // 换了位置回到那个标签上次看到的地方；同一位置重画（文件变了）时不动
  V.scrollTop = at === S.tabs[S.cur].h && S.goY == null ? y : S.goY || 0; S.goY = null;
  document.title = tabInfo(S.tabs[S.cur].h)[0] + " · codecairn";
  document.querySelectorAll("[data-back]").forEach(b => b.style.display = S.det && innerWidth <= 980 ? "inline-flex" : "none");
}
V.addEventListener("scroll", () => { S.y = V.scrollTop; }, {passive: true});
function move(dir) {
  if (S.view === "inbox") {
    const ids = [...V.querySelectorAll(".it[data-sel]")].map(x => x.dataset.sel.split(":").slice(1).join(":"));
    const i = ids.indexOf(S.sel.inbox) + dir; if (i < 0 || i >= ids.length) return;
    S.sel.inbox = ids[i]; render(); V.querySelector(".it.on")?.scrollIntoView({block: "nearest"}); return;
  }
  const L = [...$("tree").querySelectorAll("a[href]")], i = L.findIndex(a => a.classList.contains("on")), n = L[i < 0 ? 0 : i + dir];
  if (n) { go(n.getAttribute("href").slice(1)); $("tree").querySelector("a.on")?.scrollIntoView({block: "nearest"}); }
}
const closeDrawer = () => APP.classList.remove("drawer");
document.addEventListener("click", ev => {
  const t = ev.target, fresh = ev.metaKey || ev.ctrlKey;
  const cp = t.closest("[data-copy]"); if (cp) { ev.preventDefault(); navigator.clipboard?.writeText(cp.dataset.copy).then(() => toast("已复制：" + cp.dataset.copy), () => toast(cp.dataset.copy)); return; }
  if (t.closest("#wsBtn")) { $("wsMenu").hidden = !$("wsMenu").hidden; return; }
  const w = t.closest("[data-ws]"); if (w) { S.ws = w.dataset.ws; try { localStorage.setItem("cc.ws", S.ws); } catch (e) {} $("wsMenu").hidden = true; S.sel = {entries: "", inbox: ""}; S.pack = ""; S.q = $("tq").value = ""; clearAll(HIST, USE, EFF, AB); restoreTabs(); S.open = store.get("open." + S.ws, {}); history.replaceState(null, "", "#" + S.tabs[S.cur].h); reconnect(); load().catch(showErr); return; }
  if (!$("wsMenu").hidden) $("wsMenu").hidden = true;
  const tx = t.closest("[data-tabx]"); if (tx) { closeTab(+tx.dataset.tabx); return; }
  const tb = t.closest("[data-tab]"); if (tb) { go(S.tabs[+tb.dataset.tab].h); return; }
  const nv = t.closest("[data-nav]"); if (nv) { history.go(+nv.dataset.nav); return; }
  const fo = t.closest("[data-fold]"); if (fo) { const k = fo.dataset.fold; S.open[k] = !(S.open[k] ?? !!fo.dataset.dflt); store.set("open." + S.ws, S.open); tree(); return; }
  const a = t.closest("[data-act]");
  if (a) {
    if (a.dataset.confirm && !a.classList.contains("arm")) { a.classList.add("arm"); a.dataset.label = a.innerHTML; a.textContent = a.dataset.confirm; setTimeout(() => { if (a.isConnected) { a.classList.remove("arm"); a.innerHTML = a.dataset.label; } }, 3000); return; }
    act(a.dataset.act, JSON.parse(a.dataset.body)); return;
  }
  const ma = t.closest("[data-mact]"); if (ma) { modelAct(ma); return; }
  const g = t.closest("[data-go]"); if (g) { ev.preventDefault(); go(g.dataset.go, fresh); return; }
  const o = t.closest("[data-open]"); if (o) { const [v, ...id] = o.dataset.open.split(":"); if (v === "entries") openEntry(id.join(":"), "body"); else { S.sel[v] = id.join(":"); S.det = true; go(v); } return; }
  const gt = t.closest("[data-goto]"); if (gt) { ev.preventDefault(); closeDrawer(); openEntry(gt.dataset.goto, "body", fresh); return; }
  const ao = t.closest("[data-acto]"); if (ao) { const [id, sha] = ao.dataset.acto.split("|"); S.hl = sha; if (findEntry(id)) openEntry(id, "hist", fresh); else { toast("这条已不在知识库里（归档或删掉了），在修改记录里找"); S.pack = ""; S.keepHl = true; go("changes"); } return; }
  const dop = t.closest("[data-dopen]"); if (dop) { S.dopen = dop.dataset.dopen; render(); return; }
  const hd = t.closest("[data-head]"); if (hd) { $(hd.dataset.head)?.scrollIntoView({block: "start", behavior: "smooth"}); return; }
  if (t.closest("[data-more]")) { S.more = !S.more; store.set("more", S.more); render(); return; }
  const gz = t.closest("[data-gz]"); if (gz) { +gz.dataset.gz ? G.zoom(+gz.dataset.gz) : G.fit(); return; }
  const pc2 = t.closest("[data-pchg]"); if (pc2) { S.pack = pc2.dataset.pchg; go("changes", fresh); return; }
  const s = t.closest("[data-sel]"); if (s) { const [k, ...id] = s.dataset.sel.split(":"); S.sel[k] = id.join(":"); S.det = true; render(); return; }
  if (t.closest("[data-back]")) { S.det = false; render(); return; }
  const hi = t.closest("[data-hist]"); if (hi) { openEntry(hi.dataset.hist, "hist", fresh); return; }
  const up = t.closest("[data-uprob]"); if (up) { S.pe = up.dataset.uprob; S.pf = "all"; S.obs = "prob"; go("obs"); render(); V.querySelector(".ftr")?.scrollIntoView({block: "start"}); return; }
  const pf2 = t.closest("[data-pf2]"); if (pf2) { S.pack = pf2.dataset.pf2; render(); return; }
  const rt2 = t.closest("[data-rpt]"); if (rt2) { S.rpt = rt2.dataset.rpt; store.set("rpt", S.rpt); render(); RP.scrollTop = 0; return; }
  for (const k of ["dtab", "sort", "tf", "obs", "rf", "cw", "ud", "uf", "pf", "pe", "lf", "ef", "sx", "cn"]) { const b = t.closest(`[data-${k}]`); if (b) { S[k] = b.dataset[k]; if (k === "rf") S.ri = -1; render(); return; } }
  const sr = t.closest("[data-srow]"); if (sr && !t.closest("a")) { S.sx = S.sx === sr.dataset.srow ? "" : sr.dataset.srow; render(); return; }
  const ri = t.closest("[data-ri]"); if (ri) { S.ri = S.ri === +ri.dataset.ri ? -1 : +ri.dataset.ri; render(); return; }
  const pv = t.closest("[data-prov]"); if (pv) { S.prov = pv.dataset.prov; render(); return; }
  const p = t.closest("[data-pack]"); if (p) { ev.preventDefault(); closeDrawer(); go(p.dataset.pack ? "pack/" + encodeURIComponent(p.dataset.pack) : "entries", fresh); return; }
  if (t.closest("#nav a")) { closeDrawer(); return; }
  if (APP.classList.contains("drawer") && !t.closest("aside,#mMenu")) closeDrawer();
});
// 中键：标签页上是关闭，条目上是在新标签里打开
document.addEventListener("auxclick", ev => {
  if (ev.button !== 1) return;
  const tb = ev.target.closest("[data-tab]"); if (tb) { ev.preventDefault(); closeTab(+tb.dataset.tab); return; }
  const gt = ev.target.closest("[data-goto]"); if (gt) { ev.preventDefault(); openEntry(gt.dataset.goto, "body", true); }
});
document.addEventListener("change", ev => {
  const g = ev.target.closest("[data-goff]"); if (g) { S.goff = {...S.goff, [g.dataset.goff]: !g.checked}; render(); return; }
  if (ev.target.id === "gweak") { S.gweak = ev.target.checked ? "1" : ""; render(); }
});
$("lToggle").onclick = () => { S.lo = !S.lo; store.set("lo", S.lo); layout(); };
$("rToggle").onclick = () => { S.ro = !S.ro; store.set("ro", S.ro); render(); };
$("mMenu").onclick = () => APP.classList.toggle("drawer");
$("newTab").onclick = () => openPal(true);
$("tq").oninput = () => { S.q = $("tq").value; tree(); $("tree").scrollTop = 0; };
$("tMode").onclick = () => { S.mode = S.mode === "code" ? "subject" : "code"; store.set("mode", S.mode); tree(); };
$("tNeed").onclick = () => { S.filter = S.filter === "review" ? "all" : "review"; tree(); };
$("tFold").onclick = () => { document.querySelectorAll("#tree [data-fold]").forEach(x => { S.open[x.dataset.fold] = false; }); store.set("open." + S.ws, S.open); tree(); };
// 外观：跟随系统 → 浅色 → 深色
const TH = {auto: ["auto", "跟随系统"], light: ["sun", "浅色"], dark: ["moon", "深色"]};
function theme() { const r = document.documentElement; if (S.theme === "auto") delete r.dataset.theme; else r.dataset.theme = S.theme; $("thBtn").innerHTML = `${ic(TH[S.theme][0])}<em>外观</em><small>${TH[S.theme][1]}</small>`; $("thBtn").dataset.tip = "外观：" + TH[S.theme][1]; $("thBtn").setAttribute("aria-label", "外观：" + TH[S.theme][1]); }
$("thBtn").onclick = () => { S.theme = {auto: "light", light: "dark", dark: "auto"}[S.theme]; store.set("theme", S.theme); theme(); render(); };
matchMedia("(prefers-color-scheme:dark)").addEventListener("change", () => render());
// 拖动两边的分隔线调宽度，双击还原
function grip(el, key, def, sign) {
  el.addEventListener("pointerdown", ev => {
    ev.preventDefault(); el.setPointerCapture(ev.pointerId); const x0 = ev.clientX, w0 = S[key]; el.classList.add("on");
    const mv = e => { S[key] = Math.max(200, Math.min(520, w0 + (e.clientX - x0) * sign)); layout(); };
    const up = () => { el.classList.remove("on"); el.removeEventListener("pointermove", mv); store.set(key, S[key]); };
    el.addEventListener("pointermove", mv); el.addEventListener("pointerup", up, {once: true}); el.addEventListener("pointercancel", up, {once: true});
  });
  el.addEventListener("dblclick", () => { S[key] = def; store.set(key, def); layout(); });
}
grip($("gripL"), "lw", 272, 1); grip($("gripR"), "rw2", 312, -1);
// 悬停预览：鼠标停在条目链接上，弹出它的速览
let pvT;
const pvBox = $("pv");
function hidePv() { clearTimeout(pvT); pvBox.hidden = true; }
document.addEventListener("mouseover", ev => {
  const l = ev.target.closest?.("[data-goto]");
  if (ev.target.closest?.("#pv")) { clearTimeout(pvT); return; }
  if (!l || l.closest("[data-nopv]") || !matchMedia("(hover:hover)").matches) { if (!pvBox.hidden) { clearTimeout(pvT); pvT = setTimeout(hidePv, 180); } return; }
  clearTimeout(pvT);
  pvT = setTimeout(() => {
    const e = findEntry(l.dataset.goto); if (!e || !l.isConnected) return;
    pvBox.innerHTML = `<div class="pvt"><span class="sq" style="background:${pcol(e.pack)}"></span><b>${esc(nameOf(e))}</b>${attention(e) ? `<span class="chip ${isStale(e) ? "c-bad" : "c-warn"}">${isStale(e) ? FL[e.fresh] : "草稿"}</span>` : ""}</div><div class="mdv">${gistOf(e) ? `<p>${CCMd.inline(gistOf(e), findEntry)}</p>` : `<p>${esc(e.title)}</p>`}</div>`;
    pvBox.hidden = false;
    const r = l.getBoundingClientRect(), b = pvBox.getBoundingClientRect(), below = r.bottom + b.height + 12 < innerHeight;
    pvBox.style.left = Math.max(8, Math.min(r.left, innerWidth - b.width - 12)) + "px"; pvBox.style.top = Math.max(8, below ? r.bottom + 6 : r.top - b.height - 6) + "px";
  }, 380);
});
// ⌘K
const sc = $("scrim"), pq = $("pq"), prs = $("prs"); let pi = 0, PR = [], palNew = false;
function pal() {
  const q = pq.value.trim().toLowerCase(), ws = q.split(/\s+/);
  const pages = Object.keys(PAGE).filter(v => v !== "inbox" || S.data.items?.length);
  PR = [...(S.data.es || []).map(e => ({i: "note", t: nameOf(e), s: e.pack, k: [e.id, e.title, e.subject, ...(e.aliases || []), ...(e.triggers || [])].join(" "), h: eHash(e.id)})), ...(S.data.ov?.packs || []).map(p => ({i: "list", t: p.name, s: "分类首页", h: "pack/" + encodeURIComponent(p.name)})), ...pages.map(v => ({i: PAGE[v][1], t: PAGE[v][0], s: "页面", h: v})), ...(S.data.items || []).map(c => ({i: "inbox", t: c.claim, s: "候选", h: "inbox", id: c.id}))]
    .map(r => ({...r, n: !q ? (r.s === "页面" ? 0 : 1) : ws.every(w => r.t.toLowerCase().includes(w)) ? 0 : ws.every(w => (r.t + " " + r.s + " " + (r.k || "")).toLowerCase().includes(w)) ? 1 : 9}))
    .filter(r => r.n < 9).sort((a, b) => a.n - b.n).slice(0, 14);
  pi = Math.min(pi, Math.max(PR.length - 1, 0));
  prs.innerHTML = PR.map((r, i) => `<div class="r ${i === pi ? "on" : ""}" data-pi="${i}">${ic(r.i)}<span>${esc(r.t)}</span><small>${esc(r.s)}</small></div>`).join("") || `<div class="r">没有结果</div>`;
  prs.querySelector(".on")?.scrollIntoView({block: "nearest"});
}
function openPal(fresh) { palNew = fresh === true; sc.hidden = false; pq.value = ""; pi = 0; pal(); pq.focus(); }
function runPal(r, fresh) { sc.hidden = true; if (!r) return; if (r.id) { S.sel.inbox = r.id; S.det = true; } S.dtab = "body"; go(r.h, fresh || palNew); }
$("openPal").onclick = openPal;
pq.addEventListener("input", () => { pi = 0; pal(); });
prs.addEventListener("click", e => { const r = e.target.closest("[data-pi]"); if (r) runPal(PR[+r.dataset.pi], e.metaKey || e.ctrlKey); });
sc.addEventListener("click", e => { if (e.target === sc) sc.hidden = true; });
document.addEventListener("keydown", e => {
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") { e.preventDefault(); sc.hidden ? openPal() : sc.hidden = true; return; }
  if (!sc.hidden) { if (e.key === "Escape") sc.hidden = true; else if (e.isComposing) return; else if (e.key === "ArrowDown") { pi = Math.min(pi + 1, PR.length - 1); pal(); e.preventDefault(); } else if (e.key === "ArrowUp") { pi = Math.max(pi - 1, 0); pal(); e.preventDefault(); } else if (e.key === "Enter") { e.preventDefault(); runPal(PR[pi], e.metaKey || e.ctrlKey); } return; }
  if (e.key === "Escape") { hidePv(); closeDrawer(); $("wsMenu").hidden = true; if (e.target.id === "tq") { S.q = e.target.value = ""; tree(); e.target.blur(); } return; }
  if (e.target.closest("input,textarea,select") || e.metaKey || e.ctrlKey || e.altKey) return;
  const k = e.key.toLowerCase();
  if (e.key === "Enter" || e.key === " ") { const x = document.activeElement; if (x && x !== document.body && !x.matches("a[href],button,summary")) { x.click(); e.preventDefault(); } return; }
  if (k === "j") move(1);
  else if (k === "k") move(-1);
  else if (S.view === "inbox" && (e.key === "ArrowDown" || e.key === "ArrowUp")) { move(e.key === "ArrowDown" ? 1 : -1); e.preventDefault(); }
  else if (k === "i" && S.data.items?.length) go("inbox");
  else if (S.rw && (k === "a" || k === "e" || k === "y")) document.querySelector(`.main [data-act=${{a: "archive", e: "open", y: "confirm"}[k]}]`)?.click();
  else if (k === "g") go("overview");
  else if (e.key === "/") { S.lo = true; layout(); if (innerWidth <= 760) APP.classList.add("drawer"); $("tq").focus(); e.preventDefault(); }
});
addEventListener("hashchange", () => { if (parse(location.hash.slice(1)).v !== "inbox") S.det = false; if (S.keepHl) S.keepHl = false; else S.hl = ""; if (S.keepTab) S.keepTab = false; else S.dtab = "body"; render(); RP.scrollTop = 0; });
// 打开条目：地址栏带上 id（#entries/<id>），浏览器的后退能回到原来的页面
function openEntry(id, tab, fresh) {
  const e = findEntry(id); if (!e) { toast("找不到条目 " + id); return; }
  S.dtab = tab;
  const h = eHash(e.id);
  if (location.hash !== "#" + h) { S.keepHl = !!S.hl; S.keepTab = true; }
  go(h, fresh);
  if (tab === "hist") setTimeout(() => V.querySelector(".cm.hl")?.scrollIntoView({block: "center", behavior: "smooth"}), 60);
}
let rt; addEventListener("resize", () => { clearTimeout(rt); rt = setTimeout(render, 120); });

// 实时：文件变了就重新拉
let es;
function reconnect() {
  es?.close();
  es = new EventSource("/api/events" + (S.ws ? "?ws=" + encodeURIComponent(S.ws) : ""));
  es.addEventListener("ready", () => { $("syncText").textContent = "已同步"; $("pulse").style.background = ""; });
  es.addEventListener("change", () => { staleAll(HIST); load().catch(showErr); $("syncText").textContent = new Date().toTimeString().slice(0, 5) + " 更新"; });
  es.onerror = () => { $("syncText").textContent = "连接断了：codecairn ui 还在运行吗？"; $("pulse").style.background = "var(--warn)"; };
}
function showErr(e) { V.innerHTML = `<div class="empty">读不了知识库：${esc(e.message)}</div>`; }
Object.assign(S, {lo: store.get("lo", true), ro: store.get("ro", true), lw: store.get("lw", 272), rw2: store.get("rw2", 312), more: store.get("more", false), rpt: store.get("rpt", "link"), mode: store.get("mode", "subject"), open: store.get("open." + S.ws, {}), theme: store.get("theme", "auto")});
if (!TH[S.theme]) S.theme = "auto";
theme();
restoreTabs();
// 没带地址打开时回到上次的标签页；带了（通知、命令行 --view）就用它
if (location.hash.length < 2) history.replaceState(null, "", "#" + S.tabs[S.cur].h);
reconnect();
load().catch(showErr);
})();
