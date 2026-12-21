// codecairn ui：页面只读本机 /api/*，文件变了由 /api/events 通知重新拉。没有构建步骤，没有依赖。
(() => {
"use strict";
const $ = id => document.getElementById(id);
const V = $("view"), T = $("top");
const esc = s => String(s ?? "").replace(/[&<>"']/g, c => ({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;"}[c]));
const ic = (n, c = "i") => `<svg class="${c}"><use href="#i-${n}"/></svg>`;
const FL = {FRESH:"一致", TOUCHED:"有改动", CHANGED:"需复核", GONE:"文件没了", UNKNOWN:"未知"};
const KIND = {op:"操作", troubleshoot:"排障", change:"改动配方", pitfall:"坑", flow:"链路", service:"服务", data:"数据", fact:"现状"};
const FCHIP = {FRESH:"c-ok", TOUCHED:"c-acc", CHANGED:"c-bad", GONE:"c-bad", UNKNOWN:"c-warn"};
const dcls = f => "d-" + (f === "GONE" ? "CHANGED" : f || "UNKNOWN");

// 旧 id（改名前、日志里记的）解析到现在的条目
const findEntry = id => (S.data.es || []).find(e => e.id === id) || (S.data.es || []).find(e => (e.aliases || []).includes(id));
const HIST = {}; // 条目 id（或 "*" 全库）→ 修改记录
async function loadHist(key) {
  if (HIST[key]?.loading) return;
  HIST[key] = {loading: true};
  try { const r = await api("history" + (key === "*" ? "?n=300" : "?id=" + encodeURIComponent(key))); HIST[key] = r; }
  catch (e) { HIST[key] = {error: e.message, commits: []}; }
  render();
}
const S = {view:"overview", ws:"", data:{}, sel:{entries:"", inbox:""}, det:false, filter:"all", pack:"", mode:"list", dtab:"body", obs:"eff", rf:"all", ri:-1, ud:"30", uf:"used", pf:"all", pe:"", lf:"open", ef:"all", sx:""};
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
  for (const k in USE) delete USE[k];
  S.rw = ses.writable && !!TOKEN;
  S.data.items = ib.cards.flatMap(c => c.items.map((it, i) => ({...it, id: `${c.file}#${i}`, file: c.file, source: c.source, created: c.created})));
  if (!S.sel.entries && es.length) S.sel.entries = (es.find(e => e.fresh === "CHANGED") || es[0]).id;
  if (!S.data.items.find(i => i.id === S.sel.inbox)) S.sel.inbox = S.data.items[0]?.id || "";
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

// ---------- 侧栏 ----------
function side() {
  const {wsl = [], ov = {}, es = [], items = [], lint = []} = S.data;
  const cur = wsl.find(w => S.ws ? w.name === S.ws : w.current) || wsl[0] || {};
  $("wsName").textContent = cur.name || "codecairn";
  $("wsRoot").textContent = "\u200e" + (ov.root || "") + "\u200e"; $("wsRoot").title = ov.root || "";
  $("wsMenu").innerHTML = wsl.map(w => `<a data-ws="${esc(w.name)}" class="${w === cur ? "on" : ""}">${esc(w.name)}<small>${esc(w.root)}${wsScope(w)}</small></a>`).join("") || "<a>只有一个知识库</a>";
  const need = es.filter(e => e.fresh === "CHANGED" || e.fresh === "GONE").length;
  // 待核实只在还有要人看的候选时出现（triage.conflicts: human 之类关掉了自动处理时）
  const items2 = [["overview","home","分类",0], ...(items.length ? [["inbox","inbox","待核实",items.length]] : []),["entries","book","知识",need],["changes","git","修改记录",0],["lint","alert","体检",lint.filter(x => !x.state).length],["obs","pulse","可观测性",0],["models","cpu","模型",missingUsed().length]];
  $("nav").innerHTML = items2.map(x => `<a href="#${x[0]}" class="${S.view === x[0] ? "on" : ""}">${ic(x[1])}${x[2]}<span class="cnt ${x[3] ? "hot" : ""}">${x[3] || ""}</span></a>`).join("");
  const packs = {}; es.forEach(e => packs[e.pack] = (packs[e.pack] || 0) + 1);
  $("packs").innerHTML = Object.keys(packs).sort().map(p => `<div class="pack ${S.view === "entries" && S.pack === p ? "on" : ""}" data-pack="${esc(p)}"><span class="sq" style="background:${pcol(p)}"></span>${esc(p)}<span class="cnt">${packs[p]}</span></div>`).join("") + `<div class="pack" data-pack=""><span class="sq" style="background:var(--line2)"></span>全部<span class="cnt">${es.length}</span></div>`;
}
function top(title, sub, extra = "") { T.innerHTML = `<div class="crumb">${title} <span>${sub}</span></div><div class="sp"></div>${extra}`; }
const seg = (key, opts, cur) => `<div class="seg">${opts.map(o => `<button data-${key}="${o[0]}" class="${cur === o[0] ? "on" : ""}">${o[1]}</button>`).join("")}</div>`;

// ---------- 分类总览（只读）----------
// 原来要人确认的事都由 AI 处理了：首页只看知识库有哪些业务分类、每类有什么，以及 AI 最近做了什么（可撤回）。
const PCOL = ["#7b8cff", "#4fb6a5", "#d9a84e", "#c77dba", "#6aa8e8", "#e07a6a", "#8fbf5a", "#b39ddb"];
const pcol = name => { const ps = (S.data.ov?.packs || []).map(p => p.name).sort(); const i = ps.indexOf(name); return PCOL[(i < 0 ? 0 : i) % PCOL.length]; };
function overview() {
  const {ov} = S.data, f = ov.fresh, n = ov.entries, packs = ov.packs || [], acts = ov.activity || [];
  const last = ov.last_distill[0];
  top("分类", "· " + esc(ov.root));
  const subs = p => p.subjects.filter(s => s.key !== "-" || p.subjects.length > 1).slice(0, 8);
  const card = p => `<div class="pk" data-pack="${esc(p.name)}" tabindex="0" title="看 ${esc(p.name)} 里的条目" style="--pc:${pcol(p.name)}">
    <div class="pk-h"><span class="sq" style="background:var(--pc)"></span><b>${esc(p.name)}</b>${p.prefix ? `<span class="chip">${esc(p.prefix)}-</span>` : ""}${p.auto_made ? `<span class="chip c-acc" title="${esc(when(p.auto_made))} 由 AI 按新项目自动建">AI 新建</span>` : ""}<span class="sp"></span><span class="pk-n">${p.entries}<small> 条</small></span></div>
    ${p.desc ? `<p class="pk-d">${esc(p.desc.replace(/（codecairn 按项目自动建的分类）/, ""))}</p>` : ""}
    ${start(p) || `<div class="pk-s">${subs(p).map(s => `<span class="chip">${esc(s.label)}<b>${s.count}</b></span>`).join("") || `<span class="mute">还没有条目</span>`}</div>`}
    <div class="pk-f">${p.repos.length ? `${ic("git")}<span title="${esc(p.repos.join("、"))}">${esc(p.repos.slice(0, 4).join("、"))}${p.repos.length > 4 ? ` 等 ${p.repos.length} 个仓库` : ""}</span>` : `<span></span>`}<span class="sp"></span>${p.new_week ? `<span class="ok">本周 +${p.new_week}</span>` : ""}${p.drafts ? `<span class="warn">${p.drafts} 草稿</span>` : ""}${p.stale ? `<span class="bad">${p.stale} 待复核</span>` : ""}</div></div>`;
  // 整理写的“从哪看起”（OVERVIEW.md）：每个分类按业务领域分组的先看条目，直接放在分类卡片里
  const areas = p => { const out = []; String(p.overview || "").split("\n").forEach(l => { const h = l.match(/^## (.+)/); if (h) { out.push({name: h[1], items: []}); return; } const m = l.match(/^- \[`([^`]+)`\]\([^)]*\)[：:]\s*(.*)/); if (m && out.length) out[out.length - 1].items.push({id: m[1], q: m[2]}); }); return out; };
  const start = p => { const as = areas(p); if (!as.length) return ""; return `<div class="pk-w"><div class="pk-wt">从哪看起</div>${as.map(a => `<div class="pk-a"><span class="pk-an" title="${esc(a.name)}">${esc(a.name)}</span><span class="pk-ais">${a.items.map(it => { const e = findEntry(it.id); return `<a class="pk-ai" data-goto="${esc(it.id)}" title="${esc(it.q)}">${esc(e ? (e.name || e.title) : it.id)}</a>`; }).join("")}</span></div>`).join("")}</div>`; };
  // 要你看：整理发现的条目矛盾、锚定代码变了待复核的，像 Knowledge Wiki 的 escalations.md 一样排在最前面
  const need = (S.data.lint || []).filter(x => !x.state && (x.kind === "contradiction" || x.kind === "stale"));
  const needCard = need.length ? `<div class="card need"><h3>要你看<a data-go="lint">体检 ${ic("arrow")}</a></h3>${need.slice(0, 6).map(x => `<div class="ac" data-goto="${esc(x.id)}" tabindex="0"><span class="chip ${(LK[x.kind] || [])[0] || ""}">${esc((LK[x.kind] || [, x.kind])[1])}</span><span class="ac-x"><b>${esc(x.title)}</b> ${esc(x.detail)}</span></div>`).join("")}${need.length > 6 ? `<div class="ac"><span class="mute">还有 ${need.length - 6} 项，在体检里看</span></div>` : ""}</div>` : "";
  const act = a => `<div class="ac ${a.undone ? "undone" : ""}" ${a.source === "organize" && a.action === "overview" ? `data-pack="${esc(a.target)}"` : `data-acto="${esc(a.target)}|${esc(a.commit || "")}"`} tabindex="0"><span class="ac-t">${esc(when(a.time))}</span><span class="chip ${a.action === "dispute" ? "c-warn" : a.action === "archive" ? "" : "c-ok"}">${esc(a.label)}</span><span class="ac-x"><code class="tg">${esc(findEntry(a.target)?.id || a.target)}</code> ${esc(a.text || a.reason)}${a.undone ? " <span class=\"mute\">（已撤回）</span>" : ""}</span>${a.undo && !a.undone ? `<button class="ac-u" data-copy="${esc(a.undo)}" title="复制撤回命令：${esc(a.undo)}">${ic("back")}撤回</button>` : ""}</div>`;
  V.innerHTML = `<div class="ov"><div class="hello"><div><h1>${packs.length} 个业务分类 · ${n} 条知识</h1><p>新项目的第一条知识进来时会自动建新分类 · ${f.FRESH + f.TOUCHED} 条和代码一致${last ? ` · 上次沉淀 ${esc(when(last.time))}` : ""}${ov.checked_at ? ` · 上次巡检 ${esc(when(ov.checked_at))}` : ""}</p></div></div>
  ${needCard}<div class="pks">${packs.map(card).join("") || `<div class="empty" style="height:auto;padding:28px">还没有知识包</div>`}</div>
  <div class="card" style="margin-top:20px"><h3>AI 最近做了什么<a data-go="changes">全部修改记录 ${ic("arrow")}</a></h3>${acts.map(act).join("") || `<div class="empty" style="height:auto;padding:28px">${ic("check")}还没有自动动作</div>`}</div></div>`;
}
function when(s) {
  const d = new Date(s.endsWith("Z") ? s : s.replace(" ", "T"));
  if (isNaN(d)) return s;
  const now = new Date(), hm = d.toTimeString().slice(0, 5);
  if (d.toDateString() === now.toDateString()) return "今天 " + hm;
  const y = new Date(now - 864e5); if (d.toDateString() === y.toDateString()) return "昨天 " + hm;
  return `${d.getMonth() + 1}月${d.getDate()}日 ${hm}`;
}

// ---------- 知识 ----------
function mdInline(s) {
  const codes = []; const ids = new Set(S.data.es.map(e => e.id));
  s = esc(s).replace(/`([^`]+)`/g, (_, c) => { codes.push(c); return `\u0000${codes.length - 1}\u0000`; });
  s = s.replace(/\*\*([^*]+)\*\*/g, "<b>$1</b>");
  return s.replace(/\u0000(\d+)\u0000/g, (_, i) => { const c = codes[+i]; return ids.has(c) ? `<a class="wl" data-goto="${c}"><code>${c}</code></a>` : `<code>${c}</code>`; });
}
function md(src) {
  const out = []; let list = null, fence = null;
  const close = () => { if (list) { out.push(`</${list}>`); list = null; } };
  for (const l of String(src || "").split("\n")) {
    if (fence !== null) { if (l.trim().startsWith("```")) { out.push(`<pre><code>${esc(fence)}</code></pre>`); fence = null; } else fence += l + "\n"; continue; }
    const t = l.trim();
    if (t.startsWith("```")) { close(); fence = ""; continue; }
    if (!t) { close(); continue; }
    if (t.startsWith("> ")) { close(); out.push(`<blockquote>${mdInline(t.slice(2))}</blockquote>`); }
    else if (/^#{1,4} /.test(t)) { close(); out.push(`<h3>${mdInline(t.replace(/^#+ /, ""))}</h3>`); }
    else if (/^[-*] /.test(t)) { if (list !== "ul") { close(); out.push("<ul>"); list = "ul"; } out.push(`<li>${mdInline(t.slice(2))}</li>`); }
    else if (/^\d+\. /.test(t)) { if (list !== "ol") { close(); out.push("<ol>"); list = "ol"; } out.push(`<li>${mdInline(t.replace(/^\d+\. /, ""))}</li>`); }
    else if (/^\|/.test(t)) { close(); out.push(`<p class="mono" style="white-space:pre-wrap">${esc(t)}</p>`); }
    else { close(); out.push(`<p>${mdInline(t)}</p>`); }
  }
  if (fence !== null) out.push(`<pre><code>${esc(fence)}</code></pre>`);
  close(); return out.join("");
}
const dirOf = p => p.replace(/\*\*.*$/, "").replace(/[^/]*$/, "") || p;
function list(items, key, row) { return items.map(x => `<div class="it ${S.sel[key] === x.id ? "on" : ""}" tabindex="0" data-sel="${key}:${esc(x.id)}">${row(x)}</div>`).join(""); }
const hay = e => [e.id, e.name, e.title, e.pack, e.subject, ...(e.aliases || []), ...(e.triggers || [])].join(" ").toLowerCase();
function filtered() {
  const q = (S.q || "").trim().toLowerCase();
  return S.data.es.filter(e => (!S.pack || e.pack === S.pack) && (!q || q.split(/\s+/).every(w => hay(e).includes(w))) && (S.filter === "all" || (S.filter === "review" ? ["CHANGED","GONE"].includes(e.fresh) || e.status === "draft" : ["FRESH","TOUCHED"].includes(e.fresh))));
}
function entries() {
  const typing = document.activeElement && document.activeElement.id === "eq";
  const L = filtered();
  top("知识", `· ${S.pack ? `<span class="fchip">${esc(S.pack)}<a data-pack-clear title="看全部分类">${ic("x")}</a></span> ` : ""}${L.length} 条`, seg("mode", [["list","列表"],["code","按代码"]], S.mode) + seg("f", [["all","全部"],["review","要处理"],["ok","正常"]], S.filter));
  // 分类首页：整理每天按业务领域写的“从哪看起”（packs/<包>/OVERVIEW.md）；没选条目时显示它
  const ovw = S.pack && !S.q && S.mode !== "code" ? ((S.data.ov?.packs || []).find(p => p.name === S.pack) || {}).overview : "";
  const d = L.find(e => e.id === S.sel.entries) || (ovw ? null : L[0]);
  const row = e => `<span class="dot ${dcls(e.fresh)}"></span><div><div class="tt">${esc(e.name || e.title)}</div><div class="mt"><span class="mono">${esc(e.id)}</span>${e.kind ? `<span>${esc(KIND[e.kind] || e.kind)}</span>` : ""}<span>${e.status === "draft" ? "草稿" : e.verified_at ? "核实于 " + esc(e.verified_at) : ""}</span></div></div>`;
  let left;
  if (S.mode === "code") {
    const tree = {};
    L.forEach(e => e.anchors.forEach(a => a.paths.forEach(p => { const k = `${a.repo}:${dirOf(p)}`; (tree[k] = tree[k] || new Set()).add(e); })));
    const keys = Object.keys(tree).sort();
    left = keys.map(k => { const [repo, dir] = k.split(":"); return `<div class="tree"><div class="tp">${ic("folder")}<code>${esc(repo)}/${esc(dir)}</code><span class="cnt">${tree[k].size}</span></div>${[...tree[k]].map(e => `<div class="it sub ${S.sel.entries === e.id ? "on" : ""}" tabindex="0" data-sel="entries:${esc(e.id)}"><span class="dot ${dcls(e.fresh)}"></span><div class="tt">${esc(e.title)}</div></div>`).join("")}</div>`; }).join("") || `<div class="empty">没有锚定代码的条目</div>`;
  } else {
    // 按 包 → 对象 分组：对象来自 id 的第二段和 codecairn.yml 里的 naming 词表
    const groups = [];
    L.forEach(e => { const k = e.pack + "\u0000" + e.subject_key; let g = groups.find(x => x.k === k); if (!g) groups.push(g = {k, pack: e.pack, label: e.subject || e.subject_key, items: []}); g.items.push(e); });
    const packs = new Set(L.map(e => e.pack));
    left = groups.map(g => `<div class="group"><span>${packs.size > 1 && !S.pack ? `<span style="color:var(--mute)">${esc(g.pack)} · </span>` : ""}${esc(g.label)}</span><span>${g.items.length}</span></div>${list(g.items, "entries", row)}`).join("") || `<div class="empty">没有条目</div>`;
  }
  const search = `<div class="esrch">${ic("search")}<input id="eq" type="search" placeholder="搜 id、短名、标题、旧名、触发词" value="${esc(S.q || "")}" autocomplete="off"></div>`;
  if (ovw) left = `<div class="it ${d ? "" : "on"}" tabindex="0" data-sel="entries:"><span class="dot" style="background:var(--acc)"></span><div><div class="tt">从哪看起</div><div class="mt"><span>按业务领域分好的先看条目</span></div></div></div>` + left;
  V.innerHTML = `<div class="panes ${S.det ? "det" : ""}"><div class="lp">${search}${left}</div><div class="dp">${d ? entryDetail(d) : ovw ? overviewDetail(ovw) : `<div class="empty">没有条目</div>`}</div></div>`;
  const eq = $("eq");
  if (typing) { eq.focus(); eq.setSelectionRange(eq.value.length, eq.value.length); }
  eq.oninput = () => { const pos = eq.selectionStart; S.q = eq.value; entries(); const n = $("eq"); n.focus(); n.setSelectionRange(pos, pos); };
}
function overviewDetail(src) {
  // OVERVIEW.md 里的条目链接 [`id`](references/id.md) 换成 `id`，md() 会把认识的 id 变成可点的链接
  const lines = String(src).replace(/\[`([^`]+)`\]\([^)]*\)/g, "`$1`").split("\n");
  const title = (lines[0] || "").replace(/^#+\s*/, "");
  const body = lines.slice(1).filter(l => !l.startsWith("每天自动整理")).join("\n");
  return `<div class="dw"><button class="btn back" data-back style="margin-bottom:12px">${ic("back")}返回</button><h2>${esc(title)}</h2><p class="ro" style="margin:-6px 0 12px">每天自动整理：条目变了就重写；要改内容，改条目本身</p><article class="mdv">${md(body)}</article></div>`;
}
function entryDetail(d) {
  const all = S.data.es, tab = S.dtab;
  const back = all.filter(e => e.id !== d.id && (e.body || "").includes(d.id));
  const dirs = new Set(d.anchors.flatMap(a => a.paths.map(p => a.repo + ":" + dirOf(p))));
  const rel = all.filter(e => e.id !== d.id && !back.includes(e) && e.anchors.some(a => a.paths.some(p => dirs.has(a.repo + ":" + dirOf(p)))));
  const repos = d.anchors.map(a => a.repo);
  const scope = d.scope === "global" ? "全局" : repos.length ? "仅 " + repos.join("、") : "本库所有目录";
  const nClaims = d.anchors.reduce((n, a) => n + Math.max(a.claims.length, 1), 0);
  return `<div class="dw"><button class="btn back" data-back style="margin-bottom:12px">${ic("back")}返回</button><div class="meta"><span class="chip ${FCHIP[d.fresh] || "c-warn"}"><span class="sq ${dcls(d.fresh)}" style="width:6px;height:6px;border-radius:50%"></span>${FL[d.fresh] || d.fresh}</span>${d.type ? `<span class="chip">${esc(d.type.toUpperCase())} · ${esc(d.kind)}</span>` : ""}<span class="chip">${esc(d.pack)}</span><span class="chip">${esc(scope)}</span>${d.status === "draft" ? `<span class="chip c-warn">草稿</span>` : ""}</div>
  <h2>${esc(d.name || d.title)}</h2>${d.name ? `<p class="ro" style="margin:-6px 0 12px">${esc(d.title)}</p>` : ""}${propNote(d)}
  <div class="tabs">${[["body","正文"],["hist",`修改记录${HIST[d.id]?.commits ? ` <span class="cnt">${HIST[d.id].commits.length}</span>` : ""}`],["anchor",`锚点与新鲜度 <span class="cnt">${nClaims}</span>`],["meta","属性"]].map(t => `<button data-dtab="${t[0]}" class="${tab === t[0] ? "on" : ""}">${t[1]}</button>`).join("")}</div>
  ${tab === "body" ? `<article class="mdv">${md(d.body)}</article>` : ""}
  ${tab === "hist" ? histView(d.id) : ""}
  ${tab === "anchor" ? (d.anchors.length ? d.anchors.map(a => `<h4><span class="dot ${dcls(a.status)}" style="margin:0"></span>${esc(a.repo)} <span class="cnt">${esc(FL[a.status] || "未检查")}${a.commits ? ` · 之后 ${a.commits} 个提交` : ""}</span></h4>${a.note ? `<div class="note" style="margin-bottom:10px">${ic("alert")}<span>${esc(a.note)}</span></div>` : ""}<div class="box">${a.claims.length ? a.claims.map(c => `<div class="claim"><span class="dot ${dcls(a.status)}"></span><div style="flex:1"><div>${esc(c.text)}</div><code class="f">${esc(c.file)}</code>${c.fingerprint ? `<div class="diff mono"><div>${esc(c.fingerprint)}</div></div>` : ""}</div></div>`).join("") : a.paths.map(p => `<div class="claim"><span class="dot ${dcls(a.status)}"></span><div><code>${esc(p)}</code></div></div>`).join("")}</div><p class="ro">核实提交 <code>${esc(a.verified || "无")}</code>${a.local ? ` · 本地 <code>${esc(a.local)}</code>` : " · 本机没有登记这个仓库"}</p>`).join("") : `<p class="ro">这条没有锚定代码。</p>`) : ""}
  ${tab === "meta" ? `<dl class="props"><dt>条目 id</dt><dd class="mono">${esc(d.id)}${d.aliases.length ? `<div style="color:var(--mute)">旧名 ${d.aliases.map(esc).join("、")}</div>` : ""}${d.naming.length ? `<div style="color:var(--warn)">${d.naming.map(esc).join("；")}</div>` : ""}</dd><dt>短名</dt><dd>${esc(d.name || "没写（列表里显示 title）")}</dd><dt>文件</dt><dd class="mono">${esc(d.path)}</dd><dt>核实</dt><dd>${esc(d.verified_at || "还没有")}${d.verified_by ? " · " + esc(d.verified_by) : ""}</dd><dt>上次检查</dt><dd>${esc(d.checked_at ? when(d.checked_at) : "还没有")}</dd><dt>触发词</dt><dd>${d.triggers.map(t => `<span class="chip" style="margin:0 4px 4px 0">${esc(t)}</span>`).join("") || "无"}</dd><dt>作用域</dt><dd>${esc(scope)}</dd><dt>提示效果</dt><dd>被提示 ${d.hinted} 次会话 · 之后被打开 ${d.followed} 次</dd></dl>` : ""}
  ${back.length || rel.length ? `<div class="links">${back.length ? `<h4>提到这条的条目 <span class="cnt">${back.length}</span></h4>${back.map(e => `<a class="lk" data-goto="${esc(e.id)}"><span class="dot ${dcls(e.fresh)}"></span>${esc(e.title)}</a>`).join("")}` : ""}${rel.length ? `<h4>同一段代码上的条目 <span class="cnt">${rel.length}</span></h4>${rel.map(e => `<a class="lk" data-goto="${esc(e.id)}"><span class="dot ${dcls(e.fresh)}"></span>${esc(e.title)}</a>`).join("")}` : ""}</div>` : ""}</div>
  ${entryBar(d)}`;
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
  if (!h) { loadHist(id); return `<div class="empty" style="height:auto;padding:28px">读修改记录…</div>`; }
  if (h.loading) return `<div class="empty" style="height:auto;padding:28px">读修改记录…</div>`;
  if (h.git === false) return `<p class="ro">知识库不是 git 仓库，没有修改记录。建议 git init，codecairn 的每次自动写入都会单独提交。</p>`;
  if (!h.commits.length) return `<p class="ro">${h.error ? esc(h.error) : "这条还没有提交过的修改。"}</p>`;
  return `<div class="cms">${h.commits.map(c => commitCard(c, id)).join("")}</div>`;
}

function entryBar(d) {
  const prop = S.data.ib.proposals.find(p => p.id === d.id);
  if (!S.rw) {
    const c = prop ? `codecairn confirm ${d.id}` : ["CHANGED","GONE"].includes(d.fresh) ? `codecairn check ${d.id}` : d.status === "draft" ? `codecairn stamp ${d.id}` : `codecairn brief ${d.id}`;
    return `<div class="bar"><span class="ro">${ic("edit")}只读：在终端里处理</span><span class="sp" style="flex:1"></span>${cmd(c)}</div>`;
  }
  const id = {id: d.id};
  const main = prop
    ? abtn("驳回提议", "x", "drop", id, "dang", "再点一次驳回") + abtn("确认核实", "check", "confirm", id, "pri", "", "Y")
    : abtn("重新检查", "git", "check", id) + abtn("我已核实", "check", "stamp", id, ["CHANGED","GONE"].includes(d.fresh) || d.status === "draft" ? "pri" : "", "再点一次：把核实提交刷到最新");
  return `<div class="bar">${abtn("在编辑器打开", "edit", "open", id, "", "", "E")}<span class="sp" style="flex:1"></span>${main}</div>`;
}
function propNote(d) {
  const p = S.data.ib.proposals.find(p => p.id === d.id);
  return p ? `<div class="note" style="margin-bottom:16px">${ic("check")}<span><b>有一条核实提议等你确认</b>（${esc(p.proposer === "cli" ? "命令行" : p.proposer)}，${esc(when(p.created))}）：${esc(p.note || "没写复核结论")}</span></div>` : "";
}

// ---------- 修改记录（全库）----------
function changes() {
  const h = HIST["*"];
  const fw = S.cw || "all";
  top("修改记录", S.pack ? `· ${esc(S.pack)} <a class="clr" data-pack-clear>${ic("x")}</a>` : "· 知识库里每一次改动", seg("cw", [["all","全部"],["ai","AI"],["human","人工"]], fw));
  if (!h || h.loading) { if (!h) loadHist("*"); V.innerHTML = `<div class="empty">读修改记录…</div>`; return; }
  if (h.git === false) { V.innerHTML = `<div class="empty">知识库不是 git 仓库，没有修改记录</div>`; return; }
  const L = h.commits.map(c => ({...c, files: c.files.filter(f => !S.pack || f.pack === S.pack)}))
    .filter(c => c.files.length && (fw === "all" || (fw === "human" ? c.kind === "human" : c.kind !== "human")));
  const days = []; L.forEach(c => { const d = when(c.time).replace(/ \d\d:\d\d$/, ""); let g = days.find(x => x.d === d); if (!g) days.push(g = {d, cs: []}); g.cs.push(c); });
  V.innerHTML = `<div class="ov">${days.map(g => `<div class="day"><h4>${esc(g.d)}<span class="cnt">${g.cs.length}</span></h4><div class="cms">${g.cs.map(c => commitCard(c, "*")).join("")}</div></div>`).join("") || `<div class="empty" style="height:auto;padding:40px">没有修改记录</div>`}</div>`;
  if (S.hl) V.querySelector(".cm.hl")?.scrollIntoView({block: "center"});
}

// ---------- 待核实 ----------
function inbox() {
  const {items, ib} = S.data;
  top("待核实", `· ${items.length} 条候选 · ${ib.proposals.length} 条提议`);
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
  ${target ? `<h4>目标条目的速览</h4><article class="mdv box" style="padding:4px 16px">${md((target.body.split("\n").find(l => l.startsWith("> ")) || target.body.split("\n").find(l => l.trim()) || ""))}</article>` : ""}</div>
  ${S.rw ? (() => { const n = S.data.items.filter(i => i.file === c.file).length; return `<div class="bar">${abtn("打开候选卡", "edit", "open", {file: c.file}, "", "", "E")}${target ? `<button class="btn" data-goto="${esc(target.id)}">${ic("book")}去改目标条目</button>` : ""}<span class="sp" style="flex:1"></span>${abtn(n > 1 ? `处理完了，归档这张卡（${n} 条）` : "处理完了，归档", "check", "archive", {file: c.file}, "pri", n > 1 ? `再点一次：这张卡的 ${n} 条一起归档` : "", "A")}</div>`; })()
    : `<div class="bar"><span class="ro">${ic("edit")}只读：核实后改条目，再归档这张卡</span><span class="sp" style="flex:1"></span>${cmd(`codecairn inbox done ${c.file}`)}</div>`}`;
}

// ---------- 体检 ----------
const LK = {observe:["c-acc","等你判断"], "fb-incorrect":["c-bad","条目说错"], "fb-incomplete":["c-warn","条目不全"], "fb-wrong":["c-warn","用错条目"], "fb-missed":["c-warn","该用没用"], "fb-irrelevant":["","打开了用不上"], stale:["c-bad","需复核"], conflict:["c-bad","冲突"], contradiction:["c-bad","条目矛盾"], "structure-error":["c-bad","结构错误"], gap:["c-warn","知识缺口"], recur:["c-warn","反复出现"], topic:["c-acc","新主题"], missed:["c-warn","路由漏了"], blocked:["c-acc","范围外命中"], overlap:["","可能重复或冲突"], unlinked:["","缺互链"], draft:["c-warn","草稿"], "no-triggers":["","缺触发词"], naming:["","命名"], structure:["","结构提醒"], unused:["","没用过"]};
const LS = {done:["c-ok","AI 已处理"], auto:["c-acc","AI 处理中"], tip:["","可选建议"]};
function lint() {
  const all = S.data.lint, open = all.filter(x => !x.state), order = Object.keys(LK);
  const n = st => all.filter(x => x.state === st).length, nd = n("done"), na = n("auto"), nt = n("tip");
  const L = S.lf === "all" ? all : open;
  top("体检", `· ${open.length} 项要处理`);
  const g = order.map(k => [k, L.filter(x => x.kind === k)]).filter(x => x[1].length);
  const sw = open.length < all.length ? seg("lf", [["open", `要处理 ${open.length}`], ["all", `全部 ${all.length}`]], S.lf) : "";
  const rest = [nd && `${nd} 条 AI 已经处理完（写进条目、已修好、搁置或只记录）`, na && `${na} 条 AI 会在每日巡检里接着处理（补触发词、分诊）`, nt && `${nt} 条是可选的整理建议（缺互链、命名、从没用过等）`].filter(Boolean);
  const note = rest.length ? `另外 ${rest.join("，")}${S.lf === "all" ? "，现在一起列出，标着状态。" : "，默认不列出，右边切到“全部”能看到。"}` : "";
  const ch = x => x.state ? `<span class="chip ${LS[x.state][0]}" style="margin-right:6px">${LS[x.state][1]}</span>` : "";
  V.innerHTML = `<div class="ov"><div class="hello"><div><h1>${open.length ? `${open.length} 个地方要你看一眼` : "没有要你处理的"}</h1><p>最近 30 天知识库没用好、AI 处理不了的地方，以及不调模型的检查里要人判断的：过期、冲突、知识缺口、反复出现的问题、被作用域拦下。${note}</p></div>${sw}</div>
  ${g.map(([k, xs]) => `<div class="card" style="margin-top:18px"><h3><span><span class="chip ${LK[k][0]}">${LK[k][1]}</span></span><span class="cnt">${xs.length}</span></h3>${xs.map(x => `<div class="lint${x.state === "done" ? " done" : ""}" ${S.data.es.find(e => e.id === x.id) ? `data-goto="${esc(x.id)}"` : ""}><div style="flex:1"><b>${ch(x)}${esc(x.title)}</b><div class="m">${esc(x.detail)}</div></div>${x.decision ? (S.rw ? `${abtn("同意", "check", "decide-agree", {id: x.decision})}${abtn("不同意", "", "decide-disagree", {id: x.decision})}` : `<code class="ro">codecairn decisions agree ${esc(x.decision)}</code>`) : `<code class="ro">${esc(x.id)}</code>`}</div>`).join("")}</div>`).join("")}</div>`;
}

// ---------- 可观测性 ----------
function obs() {
  top("可观测性", "· 只看本机记录", seg("obs", [["eff","效果"],["ses","会话"],["use","知识使用"],["prob","问题"],["sum","运行"],["route","路由日志"],["distill","沉淀与花费"]], S.obs));
  ({eff: obsEff, ses: obsSes, sum: obsSum, use: obsUse, prob: obsProb, route: obsRoute, distill: obsDistill})[S.obs]();
}
// 知识使用、问题：按时间窗口（7 / 30 / 90 天）单独拉，切过去才拉
const USE = {};
async function loadUse(d) {
  if (USE[d]) return;
  USE[d] = {loading: true};
  try { USE[d] = await api("usage?days=" + d); } catch (e) { USE[d] = {error: e.message}; }
  if (S.view === "obs") render();
}
function useData() {
  const u = USE[S.ud];
  if (!u) loadUse(S.ud);
  if (!u || u.loading) { V.innerHTML = `<div class="empty">正在统计…</div>`; return null; }
  if (u.error) { V.innerHTML = `<div class="empty">统计失败：${esc(u.error)}</div>`; return null; }
  return u;
}
const pc = (a, b) => b ? Math.round(a / b * 100) : 0;
const FB = {missed:["c-warn","该用没用"], wrong:["c-warn","用错条目"], incorrect:["c-bad","条目说错"], incomplete:["c-warn","条目不全"], irrelevant:["","打开了用不上"]};
const FST = {fixed:["c-ok","已处理"], pending:["c-acc","处理中"], logged:["","只记录"]};
const elink = (id, label) => `<a class="ul" data-goto="${esc(id)}">${esc(label || id)}</a>`;
const hlink = id => `<a class="ul h" data-hist="${esc(id)}" title="看这条的修改记录">${ic("git")}修改记录</a>`;
// 按天堆叠的柱状图：series = [[字段, 颜色, 名字], …]，line 是叠在上面的折线字段
function dayChart(box, rows, series, line) {
  const draw = () => { if (!box.isConnected || box.clientWidth < 100 || box.clientHeight < 60) return;
    const W = box.clientWidth, Hh = box.clientHeight, L = 30, B = 22, Tp = 8, n = rows.length, tot = r => series.reduce((a, s) => a + r[s[0]], 0);
    const mx = Math.max(5, Math.ceil(Math.max(...rows.map(r => Math.max(tot(r), line ? r[line[0]] : 0))) / 5) * 5), bw = (W - L) / n, y = v => Tp + (Hh - Tp - B) * (1 - v / mx);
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
  const t = u.totals, E = u.entries, win = seg("ud", [["7","7 天"],["30","30 天"],["90","90 天"]], S.ud);
  const unused = E.filter(e => !e.hinted && !e.opened), prob = E.filter(e => Object.keys(e.problems).length || e.undone);
  const L = (S.uf === "unused" ? unused : S.uf === "prob" ? prob : E.filter(e => e.hinted || e.opened))
    .slice().sort((a, b) => S.uf === "unused" ? (a.last || "").localeCompare(b.last || "") : (b.hinted + b.organic) - (a.hinted + a.organic) || b.opened - a.opened);
  const nP = e => Object.values(e.problems).reduce((a, b) => a + b, 0) + e.undone;
  const covered = (t.prompts_hit || 0) + (t.prompts_seen || 0);
  const K = [["提问", t.prompts || 0, "次", `${t.sessions || 0} 个会话（不含在知识库目录里改条目的会话）`], ["有提示", pc(covered, t.prompts), "%", `新提示 ${t.prompts_hit || 0} 次 · 本会话已提示过 ${t.prompts_seen || 0} 次${t.prompts_catalog ? ` · 没命中给目录 ${t.prompts_catalog} 次` : ""}`], ["提示后真的打开", pc(t.followed, t.hinted), "%", `${t.followed || 0} / ${t.hinted || 0} 次（会话 × 条目）`], ["自己翻到", t.organic || 0, "次", `没提示也没在目录里、Agent 自己打开：路由漏了${t.catalog ? `；另有 ${t.catalog} 次从目录挑中` : ""}`], ["用到的条目", `${t.entries_used || 0}`, `/ ${t.entries || 0}`, `${unused.length} 条这段时间没用到`], ["注入字数", t.inject_sessions ? `${t.inject_chars_median}` : "—", t.inject_sessions ? "字/会话" : "", t.inject_sessions ? `中位数；${t.inject_sessions} 个会话共注入 ${t.injects} 次 ${t.inject_chars} 字，最多的会话 ${t.inject_chars_max} 字` : "还没有记录：升级后的 hook 才记注入字数"]];
  const mxP = Math.max(...u.packs.map(p => p.hinted + p.organic), 1);
  V.innerHTML = `<div class="ov"><div class="hello"><div><h1>${t.prompts ? `${u.days} 天 ${t.prompts} 次提问，${pc(covered, t.prompts)}% 有提示，提示后打开 ${pc(t.followed, t.hinted)}%` : `最近 ${u.days} 天没有提问记录`}</h1><p>按会话去重：同一会话里同一条目被提示多次只算一次；匹配到的条目本会话已经提示过的，不再重复提示，算“有提示”。${u.log_since ? `日志从 ${esc(when(u.log_since))} 开始记。` : "hook 还没记过日志。"}${u.log_prompts === "off" ? " 提问原文没记（route.log_prompts: off），该用没用的情况看不出来。" : ""}</p></div>${win}</div>
  <div class="kpis">${K.map(k => `<div class="kpi"><div class="lb"><span>${k[0]}</span></div><div class="v">${k[1]}<small>${k[2]}</small></div><div class="s">${esc(k[3])}</div></div>`).join("")}</div>
  <div class="card" style="margin-top:20px"><h3>每天的提问<span class="lg"><span><i style="background:var(--acc)"></i>新提示</span><span><i style="background:color-mix(in srgb,var(--acc) 40%,transparent)"></i>本会话已提示过</span><span><i style="background:var(--line2)"></i>没提示</span><span><i style="background:var(--ok);height:2px"></i>打开条目</span></span></h3><div class="fig" id="ufig"></div></div>
  <div class="card" style="margin-top:20px"><h3>按分类<span class="lg">浅色是被提示，深色是提示后打开；点一行看这个分类的条目</span></h3>${u.packs.map(p => `<div class="urow" data-pack="${esc(p.pack)}" style="cursor:pointer;grid-template-columns:minmax(0,200px) minmax(0,1fr) auto"><span style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap"><b style="font-weight:500">${esc(p.pack)}</b> <span class="mute">${p.used}/${p.entries} 条用到</span></span><span class="ub"><i style="width:${p.hinted / mxP * 100}%"></i><i style="width:${p.followed / mxP * 100}%"></i></span><em>提示 ${p.hinted} · 打开 ${pc(p.followed, p.hinted)}%${p.catalog ? ` · 目录挑中 ${p.catalog}` : ""}${p.organic ? ` · 自己翻到 ${p.organic}` : ""}${p.problems ? ` · <span style="color:var(--warn)">问题 ${p.problems}</span>` : ""}</em></div>`).join("") || `<div class="job"><div class="m">还没有分类</div></div>`}</div>
  <div class="ftr" style="margin-top:20px">${seg("uf", [["used",`用到的 ${E.length - unused.length}`],["prob",`有问题的 ${prob.length}`],["unused",`没用到的 ${unused.length}`]], S.uf)}</div>
  <div class="card" style="overflow-x:auto"><table class="log wide"><thead><tr><th>条目</th><th>分类</th><th class="num">提示</th><th class="num">提示后打开</th><th class="num">自己翻到</th><th class="num">问题</th><th>最近用到</th><th></th></tr></thead><tbody>${L.slice(0, 300).map(e => `<tr><td>${elink(e.id, e.title)}<div class="mute mono" style="font-size:11.5px">${esc(e.id)}${e.fresh === "CHANGED" || e.fresh === "GONE" ? ` · <span style="color:var(--bad)">${FL[e.fresh]}</span>` : ""}${e.status === "draft" ? " · 草稿" : ""}</div></td><td>${esc(e.pack)}</td><td class="num">${e.hinted || ""}</td><td class="num">${e.hinted ? `${e.followed} <span class="mute">${pc(e.followed, e.hinted)}%</span>` : ""}</td><td class="num">${e.organic ? `<span style="color:var(--warn)">${e.organic}</span>` : ""}</td><td class="num">${nP(e) ? `<a class="ul" data-uprob="${esc(e.id)}" style="color:var(--warn)">${nP(e)}</a>` : ""}</td><td class="t">${e.last ? esc(when(e.last)) : `<span class="mute">从没用过</span>`}</td><td>${hlink(e.id)}</td></tr>`).join("") || `<tr><td colspan="8" class="mute">没有</td></tr>`}</tbody></table></div>
  ${S.uf === "unused" && unused.length ? `<p class="mute" style="margin:10px 2px">没用到的条目不会被删；过期又 ${u.dormant_days} 天没用到的算休眠，不提醒、不自动复核。</p>` : ""}</div>`;
  dayChart($("ufig"), u.daily.map(d => ({...d, seen: d.seen || 0, miss: d.prompts - d.hit - (d.seen || 0)})), [["hit", "var(--acc)", "新提示"], ["seen", "color-mix(in srgb,var(--acc) 40%,transparent)", "本会话已提示过"], ["miss", "var(--line2)", "没提示"]], ["opens", "var(--ok)"]);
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
  const K = [["该用没用", bt.missed || 0, "提问没命中、本会话也没提示过，Agent 之后自己翻到了"], ["用错条目", bt.wrong || 0, "提示的都没打开，换了一条"], ["条目说错", bt.incorrect || 0, "会话里发现条目和实际不符"], ["条目不全", bt.incomplete || 0, "会话里用到了条目没写的"], ["改错被撤回", u.undos.length, "AI 自动改的，被撤回了"], ["运行出错", u.fails.length, `hook 和定时任务${u.totals.runs ? `（${u.totals.runs} 次巡检 ${u.totals.run_fails || 0} 次出错）` : ""}`]];
  const c = u.cost, ct = Object.values(c).reduce((a, b) => a + b, 0);
  V.innerHTML = `<div class="ov"><div class="hello"><div><h1>${n ? `${u.days} 天 ${n} 次知识库没用好，${bs.fixed || 0} 次已经处理，${bs.pending || 0} 次在处理` : `最近 ${u.days} 天没有发现知识库没用好的情况`}</h1><p>该用没用、用错条目从路由日志里看出来，不调模型，会自动补触发词；条目说错、不全${u.feedback_auto ? "由每天的巡检让模型对照会话检查" : "要开 feedback.auto 才会检查"}，写成候选卡，分诊对照代码核实后改进条目。每次修改都能撤回。</p></div>${win}</div>
  <div class="kpis">${K.map(k => `<div class="kpi"><div class="lb"><span>${k[0]}</span></div><div class="v" style="${k[1] && (k[0] === "条目说错" || k[0] === "运行出错") ? "color:var(--bad)" : ""}">${k[1]}<small>次</small></div><div class="s">${esc(k[2])}</div></div>`).join("")}</div>
  <div class="cols"><div class="card grow"><h3>每天的问题<span class="lg"><span><i style="background:var(--warn)"></i>知识库没用好</span></span></h3><div class="fig" id="pfig"></div></div>
  <div class="card"><h3>问题最多的条目</h3>${top.map(x => `<div class="job" style="align-items:center"><div style="flex:1;min-width:0">${elink(x.id, x.title || x.id)}<div class="m">${Object.entries(x.types).map(([k, v]) => `${FB[k] ? FB[k][1] : k} ${v}`).join(" · ")}</div></div><a class="ul" data-uprob="${esc(x.id)}">${x.n} 次</a></div>`).join("") || `<div class="job"><div class="m">没有</div></div>`}
  <div class="leg" style="border-top:1px solid var(--line);padding-top:12px;margin-top:4px"><div>${u.days} 天模型花费<b>$${ct.toFixed(2)}</b></div>${[["distill","沉淀"],["feedback","检查条目"],["triage","分诊"],["reverify","复核"]].filter(([k]) => c[k]).map(([k, l]) => `<div style="color:var(--mute)">${l}<b style="color:var(--ink2)">$${c[k].toFixed(2)}</b></div>`).join("")}</div></div></div>
  <div class="ftr" style="margin-top:20px">${seg("pf", [["all",`全部 ${n}`], ...Object.keys(FB).filter(k => bt[k]).map(k => [k, `${FB[k][1]} ${bt[k]}`])], S.pf)}${S.pe ? `<button class="btn" data-pe="">${esc(S.pe)} ✕</button>` : ""}</div>
  <div class="card">${P.slice(0, 200).map(p => `<div class="job"><span class="chip ${FB[p.type]?.[0] || ""}" style="margin-top:1px">${FB[p.type]?.[1] || esc(p.type)}</span><div style="flex:1;min-width:0">${elink(p.entry, p.title || p.entry)}${p.n > 1 ? `<span class="cnt-x" title="${p.ss.size} 个会话">×${p.n}</span>` : ""} ${hlink(p.entry)}
    <div class="m">${p.q ? `“${esc(p.q)}”` : ""}${p.type === "wrong" ? ` 提示了 ${(p.hinted || []).map(esc).join("、")}` : ""}${p.type === "missed" ? (p.how === "code" ? " 之后 Agent 去读了这条覆盖的代码" : p.how === "user" ? " 用户追问知识库之后才用上这条" : " 之后 Agent 自己打开了这条") : ""}${p.reason ? ` ${esc(p.reason)}` : ""}</div>
    ${(p.claims || []).length ? `<div class="m">${p.claims.map(x => "· " + esc(x)).join("<br>")}</div>` : ""}
    <div class="m" style="margin-top:3px"><span class="chip ${FST[p.state][0]}">${FST[p.state][1]}</span> ${esc(p.state === "pending" && p.ss.size > 1 && (p.type === "missed" || p.type === "wrong") ? `已有 ${p.ss.size} 个会话这样问，下次每日巡检补触发词（evals.md 回放会回退就不补）` : p.outcome)}</div></div><span class="r">${esc(when(p.time))}</span></div>`).join("") || `<div class="job"><span class="dot d-FRESH"></span><div class="m">没有</div></div>`}</div>
  <div class="cols"><div class="card"><h3>改错被撤回<span class="lg">AI 自动做的修改，被撤回的</span></h3>${u.undos.slice(0, 30).map(x => `<div class="job"><span class="chip">${esc(x.kind)}</span><div style="flex:1;min-width:0">${x.entry ? elink(x.entry, x.title || x.entry) + " " + hlink(x.entry) : ""}<div class="m">${esc(x.what)}${x.commit ? ` · <code>${esc(x.commit.slice(0, 8))}</code>` : ""}</div></div><span class="r">${esc(when(x.time))}</span></div>`).join("") || `<div class="job"><span class="dot d-FRESH"></span><div class="m">没有</div></div>`}</div>
  <div class="card"><h3>运行出错<span class="lg">hook 出错永远放行，只记在这里</span></h3>${u.fails.slice(0, 30).map(f => `<div class="job"><span class="dot d-UNKNOWN"></span><div style="flex:1;min-width:0"><b>${esc(f.source)}${f.kind ? " · " + esc(f.kind) : ""}</b><div class="m">${esc(f.error)}</div></div><span class="r">${esc(when(f.time))}</span></div>`).join("") || `<div class="job"><span class="dot d-FRESH"></span><div class="m">没有</div></div>`}</div></div></div>`;
  dayChart($("pfig"), u.daily, [["problems", "var(--warn)", "问题"]]);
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
  const card = m => { const d = D[m]; if (!d) return ""; return `<div class="kpi"><div class="lb"><span>${ABM[m][0]}</span><span class="chip ${SIG[d.sig][0]}" style="font-size:11px">${SIG[d.sig][1]}</span></div><div class="v">${ABM[m][1](d.kb)}</div><div class="s">无知识库 ${ABM[m][1](d.nokb)} · ${pc(d)}</div></div>`; };
  const pq = (u.per_q || []).map(q => { const dd = q.kb.n && q.nokb.n ? q.kb.score - q.nokb.score : null;
    return `<tr><td>${esc(q.id)}</td><td style="max-width:420px">${esc(q.q.length > 60 ? q.q.slice(0, 60) + "…" : q.q)} ${q.hint_kind === "hit" ? `<span class="chip c-acc">命中条目</span>` : q.hint_kind === "catalog" ? `<span class="chip">只给目录</span>` : `<span class="chip">没提示</span>`}</td><td class="num">${q.nokb.n ? Math.round(q.nokb.tools) : "—"} → ${q.kb.n ? Math.round(q.kb.tools) : "—"}</td><td class="num">${q.nokb.n ? fS(q.nokb.secs) : "—"} → ${q.kb.n ? fS(q.kb.secs) : "—"}</td><td class="num">${q.nokb.n ? fK(q.nokb[metric]) : "—"} → ${q.kb.n ? fK(q.kb[metric]) : "—"}</td>${sc ? `<td class="num">${q.nokb.n ? Math.round(q.nokb.score * 100) + "%" : "—"} → ${q.kb.n ? Math.round(q.kb.score * 100) + "%" : "—"}${dd != null && Math.abs(dd) >= 0.5 ? ` <span style="color:var(${dd > 0 ? "--ok" : "--warn"})">${dd > 0 ? "+" : "−"}${Math.abs(Math.round(dd * 100))}</span>` : ""}</td>` : ""}</tr>`; }).join("");
  const errs = (u.runs || []).filter(r => r.error).length;
  V.innerHTML = `<div class="ov"><div class="hello"><div><h1>${esc(h1)}</h1><p>${u.questions} 道题 × 每组 ${u.reps} 次 · ${esc(u.model)} · ${esc(when(u.time))} · ${u.shared_steer ? "两组相同引导" : "未记录共用引导"}${u.embedding_model ? " · "+esc(u.embedding_model) : ""}${u.jev_enabled ? " · Jev 已启用" : ""}</p><p>${paired.length} 道可配对 · ${more} 道增加 token · ${regressions} 道得分下降${p95}${errs ? " · "+errs+" 次失败" : ""}</p><p>${total ? "总 token 含缓存读取。下方各项按题配对取平均。" : "此结果未记录缓存读取，只能比较非缓存读 token。"}</p></div></div>
  <div class="kpis">${["tools", "code", "secs", "tokens", "total_tokens", "cost", "score"].map(card).join("")}</div>
  <div class="card" style="margin-top:20px;overflow-x:auto"><h3>两组中位数</h3><table class="log wide"><thead><tr><th></th><th class="num">工具调用</th><th class="num">读代码</th><th class="num">耗时</th><th class="num">${tokenLabel}</th><th class="num">费用</th>${sc ? `<th class="num">答对要点（平均）</th><th class="num">要点全中</th><th class="num">和要点矛盾</th>` : ""}<th class="num">总费用</th></tr></thead><tbody>${[["无知识库", N], ["<b>有知识库</b>", K]].map(([n, a]) => `<tr><td>${n}</td><td class="num">${Math.round(a.tools)}</td><td class="num">${Math.round(a.code)}</td><td class="num">${fS(a.secs)}</td><td class="num">${fK(a[metric])}</td><td class="num">$${a.cost.toFixed(4)}</td>${sc ? `<td class="num">${Math.round(a.score * 100)}%</td><td class="num">${a.full}</td><td class="num">${a.contra}</td>` : ""}<td class="num">$${a.total_cost.toFixed(2)}</td></tr>`).join("")}</tbody></table></div>
  <div class="card" style="margin-top:20px;overflow-x:auto"><h3>逐题</h3><table class="log wide"><thead><tr><th></th><th>提问</th><th class="num">工具调用</th><th class="num">耗时</th><th class="num">${tokenLabel}</th>${sc ? `<th class="num">答对要点</th>` : ""}</tr></thead><tbody>${pq}</tbody></table></div>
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
  <div class="kpis">${K.map(k => `<div class="kpi"><div class="lb"><span>${k[0]}</span></div><div class="v">${k[1]}<small>${k[2]}</small></div><div class="s">${esc(k[3])}</div></div>`).join("")}</div>
  <div class="ftr" style="margin-top:20px">${seg("ef", [["all",`全部 ${all.length}`],["kb",`用上知识库 ${kbS.length}`],["nokb",`没用上 ${all.length - kbS.length}`]], S.ef)}</div>
  <div class="card" style="overflow-x:auto"><table class="log wide"><thead><tr><th>开始</th><th>项目</th><th class="num">提问</th><th class="num">用上知识库</th><th class="num">一次解决</th><th class="num">工具调用</th><th class="num">token</th><th class="num">耗时</th></tr></thead><tbody>${L.slice(0, 200).map(s => `<tr data-srow="${esc(s.id)}"><td class="t">${esc(when(s.start))}</td><td>${esc(s.repo)}${s.period === "before" ? ` <span class="chip">装之前</span>` : ""}</td><td class="num">${s.n}</td><td class="num">${s.kb ? `<span style="color:var(--ok)">${s.kb}</span>` : ""}</td><td class="num">${sr(s) != null ? `<span style="color:var(${sr(s) >= 80 ? "--ok" : sr(s) >= 50 ? "--ink2" : "--warn"})">${sr(s)}%</span> <span class="mute">${s.ok}/${s.judged}</span>` : `<span class="mute">—</span>`}</td><td class="num">${s.tools}</td><td class="num">${fK(s.tokens)}</td><td class="num">${fS(s.secs)}</td></tr>${S.sx === s.id ? `<tr class="ex"><td colspan="8" style="padding:4px 0">${s.qs.map(qrow).join("")}</td></tr>` : ""}`).join("") || `<tr><td colspan="8" class="mute">没有会话记录</td></tr>`}</tbody></table></div></div>`;
}
function spark(vals) { const mx = Math.max(...vals, 1), n = vals.length; return `<svg viewBox="0 0 100 26" preserveAspectRatio="none"><polyline points="${vals.map((v, i) => `${(i / (n - 1) * 100).toFixed(1)},${(24 - v / mx * 20).toFixed(1)}`).join(" ")}" fill="none" stroke="var(--acc)" stroke-width="1.5" vector-effect="non-scaling-stroke"/></svg>`; }
function obsSum() {
  const o = S.data.obs, H = o.hourly;
  const calls = H.reduce((a, x) => a + x.hit + x.miss, 0), hits = H.reduce((a, x) => a + x.hit, 0);
  const cost7 = o.daily_cost.slice(-7).reduce((a, d) => a + d.cost_usd, 0);
  const errs24 = o.errors.filter(e => Date.now() - new Date(e.time) < 864e5).length;
  const K = [["提示判断", "24 小时", calls, "次", H.map(x => x.hit + x.miss)], ["有条目被提示", "24 小时", calls ? Math.round(hits / calls * 100) : 0, "%", H.map(x => x.hit)], ["hook 报错", "24 小时", errs24, "次", [0, errs24]], ["沉淀花费", "7 天", "$" + cost7.toFixed(2), "", o.daily_cost.map(d => d.cost_usd)]];
  const last = o.runs[0];
  V.innerHTML = `<div class="ov"><div class="hello"><div><h1>${errs24 ? `最近 24 小时 hook 报错 ${errs24} 次` : "运行正常"}</h1><p>${last ? `上次沉淀 ${esc(when(last.time))}：${last.sources} 个来源，${last.items} 条候选，$${last.cost_usd.toFixed(4)}` : "还没有沉淀记录"}</p></div></div>
  <div class="kpis">${K.map(k => `<div class="kpi"><div class="lb"><span>${k[0]}</span><span style="color:var(--mute)">${k[1]}</span></div><div class="v">${k[2]}<small>${k[3]}</small></div>${spark(k[4])}</div>`).join("")}</div>
  <div class="card" style="margin-top:20px"><h3>每小时的提示判断<span class="lg"><span><i style="background:var(--acc)"></i>提示了条目</span><span><i style="background:var(--line2)"></i>没提示（范围外被拦下或本会话已提示）</span></span></h3><div class="fig" id="fig"></div></div>
  <div class="card" style="margin-top:20px"><h3>最近报错<span class="lg">hook 出错永远放行，只记在这里</span></h3>${o.errors.slice(0, 10).map(e => `<div class="job"><span class="dot d-UNKNOWN"></span><div style="flex:1"><b>${esc(e.kind)}</b><div class="m">${esc(e.error)}</div></div><span class="r">${esc(when(e.time))}</span></div>`).join("") || `<div class="job"><span class="dot d-FRESH"></span><div class="m">没有报错</div></div>`}</div></div>`;
  const box = $("fig");
  const draw = () => { if (!box.isConnected || box.clientWidth < 100 || box.clientHeight < 60) return; const W = box.clientWidth, Hh = box.clientHeight, L = 30, B = 22, Tp = 8, n = H.length, mx = Math.max(5, Math.ceil(Math.max(...H.map(x => x.hit + x.miss)) / 5) * 5), bw = (W - L) / n, y = v => Tp + (Hh - Tp - B) * (1 - v / mx);
    let g = ""; for (let i = 0; i <= 2; i++) { const v = mx * i / 2; g += `<line x1="${L}" x2="${W}" y1="${y(v)}" y2="${y(v)}" stroke="var(--line)"/><text x="${L - 6}" y="${y(v) + 4}" text-anchor="end">${v}</text>`; }
    H.forEach((x, i) => { const X = L + i * bw + bw * .18, w = bw * .64; g += `<rect x="${X}" y="${y(x.hit + x.miss)}" width="${w}" height="${y(x.hit) - y(x.hit + x.miss)}" fill="var(--line2)" rx="2"/><rect x="${X}" y="${y(x.hit)}" width="${w}" height="${y(0) - y(x.hit)}" fill="var(--acc)" rx="2"/>`; if (i % (W < 520 ? 6 : 3) === 0) g += `<text x="${X + w / 2}" y="${Hh - 6}" text-anchor="middle">${x.hour}</text>`; });
    box.innerHTML = `<svg>${g}</svg>`; };
  new ResizeObserver(draw).observe(box);
}
function obsRoute() {
  const o = S.data.obs, EV = {prompt:"提问", tool:"读写代码", open:"打开条目"};
  const L = o.route.filter(r => S.rf === "all" || (S.rf === "miss" ? r.event === "prompt" && !(r.ids || []).length && !r.out_of_scope : S.rf === "blocked" ? r.out_of_scope : (r.ids || []).length));
  V.innerHTML = `<div class="ov"><div class="hello"><div><h1>每一次提示是怎么决定的</h1><p>最近 200 条记录。点一行看各条目的分数。</p></div></div>
  <div class="ftr">${seg("rf", [["all","全部"],["hit","提示了"],["blocked","范围外被拦下"]], S.rf)}</div>
  <div class="card" style="overflow-x:auto"><table class="log"><thead><tr><th>时间</th><th>事件</th><th>目录</th><th>提示的条目</th></tr></thead><tbody>${L.map((r, i) => `<tr data-ri="${i}"><td class="t">${esc(when(r.time))}</td><td><span class="chip">${esc(EV[r.event] || r.event)}</span></td><td class="qq"><code>${esc((r.cwd || "").replace(/^.*\/([^/]+\/[^/]+)$/, "…/$1"))}</code></td><td>${(r.ids || []).map(id => `<span class="sc">${esc(id)}${r.scores && r.scores[id] != null ? `<b>${r.scores[id]}</b>` : ""}</span>`).join("") || `<span style="color:var(--mute)">无</span>`}${r.skipped_seen ? `<div style="color:var(--mute);font-size:12px">本会话提示过 ${r.skipped_seen} 条，跳过</div>` : ""}${r.out_of_scope ? `<div style="color:var(--acc);font-size:12px">范围外被拦下：${Object.keys(r.out_of_scope).map(esc).join("、")}</div>` : ""}</td></tr>${S.ri === i ? `<tr class="ex"><td colspan="4"><div class="why">${Object.entries(r.scores || {}).map(([k, v]) => `<div><code>${esc(k)}</code>：${v} 分${(r.ids || []).includes(k) ? "，已提示" : "，没提示（去重或不在前几名）"}</div>`).join("") || "<div>没有分数记录</div>"}${Object.entries(r.out_of_scope || {}).map(([k, v]) => `<div><code>${esc(k)}</code>：${v} 分，锚定的仓库不含当前目录，没提示</div>`).join("")}<div class="m">会话 ${esc(r.session_id || "")}</div></div></td></tr>` : ""}`).join("") || `<tr><td colspan="4" style="color:var(--mute)">没有记录</td></tr>`}</tbody></table></div></div>`;
}
const kt = n => n >= 1e6 ? (n / 1e6).toFixed(1) + "M" : n >= 1e3 ? (n / 1e3).toFixed(1) + "k" : String(n || 0);
function obsDistill() {
  const o = S.data.obs, days = o.daily_cost, mx = Math.max(...days.map(d => d.cost_usd), 0.0001), tot = days.reduce((a, d) => a + d.cost_usd, 0);
  const B = o.monthly_budget, sp = o.month_spent, proj = o.day_of_month ? sp / o.day_of_month * o.days_in_month : sp;
  const pct = v => Math.min(100, v / B * 100).toFixed(1);
  const budget = B > 0
    ? `<div class="card" style="margin-top:20px;padding:0 16px 16px"><h3 style="margin:0 -16px">本月额度<span class="lg">${o.on_budget_exceeded === "warn" ? "超过后只提醒" : "到上限后暂停沉淀到下个月"}</span></h3>
      <div class="meter"><i class="pj" style="width:${pct(proj)}%"></i><i style="width:${pct(sp)}%;${sp >= B ? "background:var(--bad)" : ""}"></i></div>
      <div class="leg" style="padding:6px 0 0"><div>已花<b>$${sp.toFixed(2)}</b></div><div>上限<b>$${B.toFixed(2)}</b></div><div>按现在的速度月底<b style="${proj > B ? "color:var(--bad)" : ""}">$${proj.toFixed(2)}</b></div></div>
      ${sp >= B ? `<div class="note" style="margin-top:12px">${ic("alert")}<span>${o.on_budget_exceeded === "warn" ? "已超过本月上限，沉淀照常进行" : "已到本月上限，沉淀暂停到下个月"}</span></div>` : proj > B ? `<div class="note" style="margin-top:12px">${ic("alert")}<span>照这个速度，月底前会到上限</span></div>` : ""}</div>`
    : `<div class="card" style="margin-top:20px"><h3>本月额度<span class="lg">没设上限</span></h3><p class="ro" style="padding:0 16px 14px;margin:0">本月已花 $${sp.toFixed(2)}。要设上限，在 codecairn.yml 里加 <code>distill.monthly_budget_usd: 5</code>（到上限默认暂停沉淀，<code>on_budget_exceeded: warn</code> 改成只提醒）。</p></div>`;
  const tk = o.has_tokens;
  V.innerHTML = `<div class="ov"><div class="hello"><div><h1>14 天沉淀花费 $${tot.toFixed(2)}</h1><p>模型 ${esc(o.model)} · 单次调用上限 $${esc(o.budget_per_call)}${tk ? "" : " · 旧的沉淀记录没有 token 数，升级后的运行才有"}</p></div></div>
  ${budget}
  <div class="cols" style="margin-top:20px"><div class="card"><h3>每次运行</h3><div style="overflow-x:auto"><table class="log wide"><thead><tr><th>时间</th><th class="num">来源</th><th class="num">候选</th>${tk ? `<th class="num">输入</th><th class="num">输出</th><th class="num">缓存读</th>` : ""}<th class="num">花费</th></tr></thead><tbody>${o.runs.slice(0, 30).map(r => `<tr><td class="t">${esc(when(r.time))}</td><td class="num">${r.sources}</td><td class="num">${r.items}</td>${tk ? `<td class="num mono">${kt(r.input_tokens)}</td><td class="num mono">${kt(r.output_tokens)}</td><td class="num mono">${kt(r.cache_read_input_tokens)}</td>` : ""}<td class="num mono">$${r.cost_usd.toFixed(4)}</td></tr>`).join("") || `<tr><td colspan="7" style="color:var(--mute)">还没有沉淀记录</td></tr>`}</tbody></table></div></div>
  <div class="card"><h3>每日花费 · USD</h3><div class="costs">${days.map((d, i) => `<div><em>${d.cost_usd ? d.cost_usd.toFixed(2) : ""}</em><span style="height:${d.cost_usd / mx * 70}%"></span><small>${(days.length - 1 - i) % 2 ? "&nbsp;" : d.day.slice(5).replace("-", "/")}</small></div>`).join("")}</div><div class="leg" style="padding-top:14px"><div>平均每条候选<b>${(() => { const it = o.runs.reduce((a, r) => a + r.items, 0), c = o.runs.reduce((a, r) => a + r.cost_usd, 0); return it ? "$" + (c / it).toFixed(4) : "—"; })()}</b></div></div></div></div></div>`;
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
  top("模型", "· 服务商、密钥，沉淀和评测用哪个模型");
  V.innerHTML = `<div class="ov"><div class="hello"><div><h1>${miss.length ? `${miss.length} 个选中的模型还缺密钥` : "模型"}</h1><p>先在下面选一个服务商，填密钥，再从它的模型列表里挑模型。服务商和选择存在 <code>${esc(M.personal)}</code>，密钥存在${esc(M.store)}，都不在知识库里、不进 git。设了同名环境变量时环境变量优先。</p></div></div>
  ${rw ? "" : `<div class="note" style="margin-top:16px">${ic("alert")}<span>这个页面是只读的：在终端里运行 <code>codecairn ui</code> 打开的页面才能改模型和密钥。</span></div>`}
  ${M.warn ? `<div class="note" style="margin-top:16px">${ic("alert")}<span>${esc(M.warn)}</span></div>` : ""}
  <div class="card pv" style="margin-top:20px"><div class="pvl">${P.map(p => { const [c, t] = provState(p); return `<button class="pvi ${p.id === S.prov ? "on" : ""}" data-prov="${esc(p.id)}"><b>${esc(p.name)}</b><span class="chip ${c}">${t}</span></button>`; }).join("")}
    ${rw ? `<button class="pvi add ${S.prov === "+" ? "on" : ""}" data-prov="+">${ic("plus")}<b>添加服务商</b></button>` : ""}</div>
    <div class="pvd">${S.prov === "+" ? provNew() : provDetail(P.find(p => p.id === S.prov), rw)}</div></div>
  <div class="card" style="margin-top:20px"><h3>用哪个模型<span class="lg">从上面启用的模型里选</span></h3><div class="mform">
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
const views = {overview, inbox, entries, changes, lint, obs, models};
function render() {
  const [h, ...rest] = location.hash.slice(1).split("/"); S.view = views[h] ? h : "overview";
  if (S.view === "entries" && rest.length) { const e = findEntry(decodeURIComponent(rest.join("/"))); if (e) { S.sel.entries = e.id; S.det = true; } }
  if (!S.data.ov) return;
  side(); views[S.view]();
  document.querySelectorAll("[data-back]").forEach(b => b.style.display = S.det && innerWidth <= 980 ? "inline-flex" : "none");
}
function move(dir) {
  const key = S.view; if (key !== "inbox" && key !== "entries") return;
  const ids = [...V.querySelectorAll(".it[data-sel]")].map(x => x.dataset.sel.split(":").slice(1).join(":"));
  const i = ids.indexOf(S.sel[key]) + dir; if (i < 0 || i >= ids.length) return;
  S.sel[key] = ids[i]; render(); V.querySelector(".it.on")?.scrollIntoView({block: "nearest"});
}
document.addEventListener("click", ev => {
  const t = ev.target;
  const cp = t.closest("[data-copy]"); if (cp) { navigator.clipboard?.writeText(cp.dataset.copy).then(() => toast("已复制：" + cp.dataset.copy), () => toast(cp.dataset.copy)); return; }
  if (t.closest("#wsBtn")) { $("wsMenu").hidden = !$("wsMenu").hidden; return; }
  const w = t.closest("[data-ws]"); if (w) { S.ws = w.dataset.ws; try { localStorage.setItem("cc.ws", S.ws); } catch (e) {} $("wsMenu").hidden = true; S.sel = {entries: "", inbox: ""}; S.pack = ""; reconnect(); load(); return; }
  const a = t.closest("[data-act]");
  if (a) {
    if (a.dataset.confirm && !a.classList.contains("arm")) { a.classList.add("arm"); a.dataset.label = a.innerHTML; a.textContent = a.dataset.confirm; setTimeout(() => { if (a.isConnected) { a.classList.remove("arm"); a.innerHTML = a.dataset.label; } }, 3000); return; }
    act(a.dataset.act, JSON.parse(a.dataset.body)); return;
  }
  const ma = t.closest("[data-mact]"); if (ma) { modelAct(ma); return; }
  const g = t.closest("[data-go]"); if (g) { location.hash = g.dataset.go; return; }
  const o = t.closest("[data-open]"); if (o) { const [v, ...id] = o.dataset.open.split(":"); S.sel[v] = id.join(":"); S.det = true; location.hash = v; render(); return; }
  const gt = t.closest("[data-goto]"); if (gt) { openEntry(gt.dataset.goto, "body"); return; }
  const ao = t.closest("[data-acto]"); if (ao && !t.closest("[data-copy]")) { const [id, sha] = ao.dataset.acto.split("|"); S.hl = sha; if (findEntry(id)) openEntry(id, "hist"); else { toast("这条已不在知识库里（归档或删掉了），在修改记录里找"); S.keepHl = true; location.hash = "changes"; } return; }
  const dop = t.closest("[data-dopen]"); if (dop) { S.dopen = dop.dataset.dopen; render(); return; }
  if (t.closest("[data-pack-clear]")) { S.pack = ""; render(); return; }
  const s = t.closest("[data-sel]"); if (s) { const [k, ...id] = s.dataset.sel.split(":"); S.sel[k] = id.join(":"); S.det = true; if (k === "entries") history.replaceState(null, "", "#entries/" + encodeURIComponent(S.sel[k])); render(); return; }
  if (t.closest("[data-back]")) { S.det = false; render(); return; }
  const hi = t.closest("[data-hist]"); if (hi) { openEntry(hi.dataset.hist, "hist"); return; }
  const up = t.closest("[data-uprob]"); if (up) { S.pe = up.dataset.uprob; S.pf = "all"; S.obs = "prob"; location.hash = "obs"; render(); V.querySelector(".ftr")?.scrollIntoView({block: "start"}); return; }
  for (const k of ["mode", "f", "dtab", "obs", "rf", "cw", "ud", "uf", "pf", "pe", "lf", "ef", "sx"]) { const b = t.closest(`[data-${k}]`); if (b) { S[k === "f" ? "filter" : k] = b.dataset[k]; if (k === "rf") S.ri = -1; render(); return; } }
  const sr = t.closest("[data-srow]"); if (sr && !t.closest("a")) { S.sx = S.sx === sr.dataset.srow ? "" : sr.dataset.srow; render(); return; }
  const ri = t.closest("[data-ri]"); if (ri) { S.ri = S.ri === +ri.dataset.ri ? -1 : +ri.dataset.ri; render(); return; }
  const pv = t.closest("[data-prov]"); if (pv) { S.prov = pv.dataset.prov; render(); return; }
  const p = t.closest("[data-pack]"); if (p) { S.pack = p.dataset.pack; location.hash = "entries"; render(); return; }
});
// ⌘K
const sc = $("scrim"), pq = $("pq"), prs = $("prs"); let pi = 0, PR = [];
const PAGES = [["home","去总览","overview"],["inbox","去待核实","inbox"],["book","去知识列表","entries"],["git","去修改记录","changes"],["alert","去体检","lint"],["pulse","去可观测性","obs"],["cpu","去模型和密钥","models"]];
function pal() {
  const q = pq.value.trim().toLowerCase();
  PR = [...PAGES.map(c => ({i: c[0], t: c[1], s: "页面", go: c[2]})), ...(S.data.es || []).map(e => ({i: "book", t: e.name || e.title, s: e.id, k: [e.title, e.pack, e.subject, ...(e.aliases || []), ...(e.triggers || [])].join(" "), v: "entries", id: e.id})), ...(S.data.items || []).map(c => ({i: "inbox", t: c.claim, s: "候选", v: "inbox", id: c.id}))]
    .filter(r => !q || (r.t + " " + r.s + " " + (r.k || "")).toLowerCase().includes(q)).slice(0, 12);
  pi = Math.min(pi, Math.max(PR.length - 1, 0));
  prs.innerHTML = PR.map((r, i) => `<div class="r ${i === pi ? "on" : ""}" data-pi="${i}">${ic(r.i)}<span>${esc(r.t)}</span><small>${esc(r.s)}</small></div>`).join("") || `<div class="r">没有结果</div>`;
}
function openPal() { sc.hidden = false; pq.value = ""; pi = 0; pal(); pq.focus(); }
function runPal(r) { sc.hidden = true; if (!r) return; if (r.go) location.hash = r.go; else { S.sel[r.v] = r.id; S.det = true; S.dtab = "body"; if (location.hash === "#" + r.v) render(); else location.hash = r.v; } }
$("openPal").onclick = openPal;
pq.addEventListener("input", () => { pi = 0; pal(); });
prs.addEventListener("click", e => { const r = e.target.closest("[data-pi]"); if (r) runPal(PR[+r.dataset.pi]); });
sc.addEventListener("click", e => { if (e.target === sc) sc.hidden = true; });
document.addEventListener("keydown", e => {
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") { e.preventDefault(); sc.hidden ? openPal() : sc.hidden = true; return; }
  if (!sc.hidden) { if (e.key === "Escape") sc.hidden = true; else if (e.key === "ArrowDown") { pi = Math.min(pi + 1, PR.length - 1); pal(); e.preventDefault(); } else if (e.key === "ArrowUp") { pi = Math.max(pi - 1, 0); pal(); e.preventDefault(); } else if (e.key === "Enter") runPal(PR[pi]); return; }
  if (e.target.closest("input,textarea") || e.metaKey || e.ctrlKey || e.altKey) return;
  const k = e.key.toLowerCase();
  if (k === "j" || e.key === "ArrowDown") { move(1); e.preventDefault(); }
  else if (k === "k" || e.key === "ArrowUp") { move(-1); e.preventDefault(); }
  else if (k === "i") location.hash = "inbox";
  else if (S.rw && (k === "a" || k === "e" || k === "y")) { const b = V.querySelector(`.bar [data-act=${{a: "archive", e: "open", y: "confirm"}[k]}]`); if (b) b.click(); }
  else if (k === "g") location.hash = "overview";
  else if (e.key === "/" && $("eq")) { $("eq").focus(); e.preventDefault(); }
  else if (e.key === "Enter") document.activeElement?.closest?.(".it")?.click();
});
addEventListener("hashchange", () => { S.det = false; if (S.keepHl) S.keepHl = false; else S.hl = ""; render(); V.querySelector(".dp")?.scrollTo(0, 0); });
// 打开条目：地址栏带上 id（#entries/<id>），浏览器的后退能回到原来的页面
function openEntry(id, tab) {
  const e = findEntry(id); if (!e) { toast("找不到条目 " + id); return; }
  S.sel.entries = e.id; S.dtab = tab; S.det = true;
  const h = "#entries/" + encodeURIComponent(e.id);
  if (location.hash !== h) { S.keepHl = !!S.hl; location.hash = h; } else render();
  if (tab === "hist") setTimeout(() => V.querySelector(".cm.hl")?.scrollIntoView({block: "center", behavior: "smooth"}), 60);
}
let rt; addEventListener("resize", () => { clearTimeout(rt); rt = setTimeout(render, 120); });

// 实时：文件变了就重新拉
let es;
function reconnect() {
  es?.close();
  es = new EventSource("/api/events" + (S.ws ? "?ws=" + encodeURIComponent(S.ws) : ""));
  es.addEventListener("ready", () => { $("syncText").textContent = "已同步 · 文件变化时自动刷新"; $("pulse").style.background = ""; });
  es.addEventListener("change", () => { for (const k in HIST) delete HIST[k]; load().catch(showErr); $("syncText").textContent = "已同步 · " + new Date().toTimeString().slice(0, 5) + " 刚刚更新"; });
  es.onerror = () => { $("syncText").textContent = "连接断了：codecairn ui 还在运行吗？"; $("pulse").style.background = "var(--warn)"; };
}
function showErr(e) { V.innerHTML = `<div class="empty">读不了知识库：${esc(e.message)}</div>`; }
reconnect();
load().catch(showErr);
})();
