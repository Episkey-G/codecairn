// 条目正文的 Markdown 渲染。只支持条目里会用到的写法，不引第三方库；所有文本先转义再加标签。
(() => {
"use strict";
const esc = s => String(s ?? "").replace(/[&<>"']/g, c => ({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;"}[c]));

// find(id) 返回条目（或 undefined）：正文里的 `id`、[[id]]、[文字](id.md) 指向已知条目时变成站内链接
function inline(src, find) {
  const codes = [], html = [];
  const hold = h => `\u0001${html.push(h) - 1}\u0001`;
  let s = esc(String(src).replace(/[\u0000\u0001]/g, "")).replace(/(`+)([\s\S]+?)\1/g, (_, t, c) => `\u0000${codes.push(c.trim().replace(/\s*\n\s*/g, " ")) - 1}\u0000`);
  const plain = t => t.replace(/\u0000(\d+)\u0000/g, (_, i) => `<code>${codes[+i]}</code>`);
  const wl = (e, label) => hold(`<a class="wl" data-goto="${esc(e.id)}">${label}</a>`);
  s = s.replace(/\[\[([^\]|]+)(?:\|([^\]]+))?\]\]/g, (m, id, t) => { const e = find(id.trim()); return e ? wl(e, plain(t || e.name || e.id)) : m; });
  s = s.replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, (m, t, u) => {
    const e = find(u.replace(/[#?].*$/, "").split("/").pop().replace(/\.md$/, ""));
    if (e && !/^https?:/.test(u)) return wl(e, plain(t));
    return /^https?:\/\//.test(u) ? hold(`<a class="xl" href="${u}" target="_blank" rel="noreferrer noopener">${plain(t)}</a>`) : `${t}（${u}）`;
  });
  s = s.replace(/https?:\/\/[^\s<>\u0000\u0001（）()，。；、|]+/g, u => { const tail = (u.match(/(?:&(?:quot|#39|gt|lt);|[.,;:])+$/) || [""])[0]; u = u.slice(0, u.length - tail.length); return hold(`<a class="xl" href="${u}" target="_blank" rel="noreferrer noopener">${u}</a>`) + tail; });
  // 正文里直接写的条目 id（或 id.md）也能点
  s = s.replace(/[A-Za-z0-9_]+(?:-[A-Za-z0-9_]+)+(?:\.md(?![A-Za-z0-9]))?/g, m => { const e = find(m.replace(/\.md$/, "")); return e ? wl(e, m) : m; });
  s = s.replace(/\*\*([\s\S]+?)\*\*/g, "<b>$1</b>").replace(/~~(.+?)~~/g, "<s>$1</s>").replace(/(^|[\s（(])\*([^*\s][^*]*)\*(?=$|[\s，。；：、）).,])/g, "$1<i>$2</i>");
  s = s.replace(/\u0000(\d+)\u0000/g, (_, i) => { const c = codes[+i], e = find(c) || (c.endsWith(".md") ? find(c.split("/").pop().slice(0, -3)) : undefined); return e ? `<a class="wl" data-goto="${esc(e.id)}"><code>${c}</code></a>` : `<code>${c}</code>`; });
  s = s.replace(/\n/g, "<br>");
  return s.replace(/\u0001(\d+)\u0001/g, (_, i) => html[+i]);
}

// 一段里的换行：写满一行、又没说完一句的（按宽度折行的文本）接回去，中文之间不加空格；短行和句末的换行是有意分行，保留
function joinLines(ls) {
  const wide = s => [...s].reduce((n, c) => n + (c > "\u2e80" ? 2 : 1), 0), cjk = c => c > "\u2e80";
  return ls.reduce((a, l) => { const last = a.slice(a.lastIndexOf("\n") + 1), open = (a.match(/`/g) || []).length % 2; return a + (open ? " " : wide(last) < 60 || /[。！？；：.!?;:][”’」』）)*`]*$/.test(last) ? "\n" : cjk(a.slice(-1)) || cjk(l[0]) ? "" : " ") + l; });
}

// 表格一行拆成单元格：反引号里的 | 和 \| 不算分隔
function cells(l) {
  const out = []; let cur = "", code = false;
  l = l.trim().replace(/^\|/, "").replace(/\|$/, "");
  for (let i = 0; i < l.length; i++) {
    if (l[i] === "\\" && l[i + 1] === "|") { cur += "|"; i++; continue; }
    if (l[i] === "`") code = !code;
    if (l[i] === "|" && !code) { out.push(cur.trim()); cur = ""; } else cur += l[i];
  }
  out.push(cur.trim());
  return out;
}

const LI = /^(\s*)([-*+]|\d+[.)])\s+(.*)$/;
function listHTML(items, find) {
  let i = 0;
  const walk = ind => {
    const ol = /\d/.test(items[i].mark); let h = ol ? "<ol>" : "<ul>";
    while (i < items.length && items[i].ind >= ind && (items[i].ind > ind || /\d/.test(items[i].mark) === ol)) {
      const it = items[i++], task = it.text.match(/^\[([ xX])\]\s+(.*)$/);
      h += `<li${ol ? ` value="${parseInt(it.mark, 10)}"` : task ? ` class="task"` : ""}>${task ? `<input type="checkbox" disabled ${task[1] === " " ? "" : "checked"}>` : ""}${inline(joinLines([task ? task[2] : it.text, ...it.more]), find)}`;
      if (i < items.length && items[i].ind > it.ind) h += walk(items[i].ind);
      h += "</li>";
    }
    return h + (ol ? "</ol>" : "</ul>");
  };
  let h = ""; while (i < items.length) h += walk(items[i].ind);
  return h;
}

// render 返回 {html, heads}；heads 是给大纲用的标题：[{id, level, text}]
function render(src, find = () => undefined, heads = []) {
  const L = String(src || "").replace(/\r/g, "").replace(/\t/g, "    ").replace(/<!--[\s\S]*?-->/g, "").split("\n"), out = [];
  let i = 0;
  while (i < L.length) {
    const l = L[i], t = l.trim(); let m;
    if (!t) { i++; continue; }
    if ((m = t.match(/^(`{3,}|~{3,})(.*)$/))) {
      const buf = [], pad = l.length - l.trimStart().length; i++;
      while (i < L.length && !L[i].trim().startsWith(m[1])) buf.push(L[i++].replace(new RegExp(`^ {0,${pad}}`), ""));
      i++; out.push(`<pre><code>${esc(buf.join("\n"))}</code></pre>`); continue;
    }
    if ((m = t.match(/^(#{1,6})\s+(.*?)\s*#*$/))) {
      const id = "h-" + heads.length, lv = Math.min(Math.max(m[1].length, 2), 5);
      heads.push({id, level: m[1].length, text: m[2].replace(/[`*]/g, "").replace(/\[([^\]]+)\]\([^)]*\)/g, "$1")});
      out.push(`<h${lv} id="${id}">${inline(m[2], find)}</h${lv}>`); i++; continue;
    }
    if (/^([-*_])(\s*\1){2,}$/.test(t)) { out.push("<hr>"); i++; continue; }
    if (t.startsWith(">")) {
      const buf = []; while (i < L.length && L[i].trim().startsWith(">")) buf.push(L[i++].trim().replace(/^>\s?/, ""));
      const c = buf[0].match(/^\[!(\w+)\][+-]?\s*(.*)$/), body = render((c ? buf.slice(1) : buf).join("\n"), find, []).html;
      out.push(`<blockquote${c ? ` class="co-${esc(c[1].toLowerCase())}"` : ""}>${c ? `<b class="cot">${inline(c[2] || c[1], find)}</b>` : ""}${body}</blockquote>`); continue;
    }
    if (t.startsWith("|") && i + 1 < L.length && /^\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?$/.test(L[i + 1].trim())) {
      const head = cells(t), rows = []; i += 2;
      while (i < L.length && L[i].trim().startsWith("|")) rows.push(cells(L[i++]));
      out.push(`<div class="tw"><table><thead><tr>${head.map(c => `<th>${inline(c, find)}</th>`).join("")}</tr></thead><tbody>${rows.map(r => `<tr>${head.map((_, k) => `<td>${inline(r[k] || "", find)}</td>`).join("")}</tr>`).join("")}</tbody></table></div>`); continue;
    }
    if (LI.test(l)) {
      const items = [];
      while (i < L.length) {
        const x = L[i].match(LI);
        if (x) { items.push({ind: x[1].length, mark: x[2], text: x[3], more: []}); i++; continue; }
        if (!L[i].trim()) { // 空行后面还是列表项，算同一个列表
          let j = i + 1; while (j < L.length && !L[j].trim()) j++;
          if (j < L.length && LI.test(L[j])) { i = j; continue; }
          break;
        }
        // 紧跟着的普通行算这一项的续行，没缩进也算（和标准 Markdown 一致）
        if (!/^\s*(```|~~~|\||>|#{1,6}\s|([-*_])(\s*\2){2,}\s*$)/.test(L[i])) { items[items.length - 1].more.push(L[i++].trim()); continue; }
        break;
      }
      out.push(listHTML(items, find)); continue;
    }
    const buf = [t]; i++;
    while (i < L.length && L[i].trim() && !LI.test(L[i]) && !/^\s*(#{1,6}\s|>|```|~~~|\|)/.test(L[i])) buf.push(L[i++].trim());
    out.push(`<p>${inline(joinLines(buf), find)}</p>`);
  }
  return {html: out.join(""), heads};
}
window.CCMd = {render, inline, esc};
})();
