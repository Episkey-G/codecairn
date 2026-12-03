package status

import (
	"bytes"
	"html/template"
	"net/url"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
)

var page = template.Must(template.New("status").Funcs(template.FuncMap{
	"disp": core.Display,
	"ts":   func(s string) string { return strings.Replace(core.Head(s, 16), "T", " ", 1) },
	"low":  strings.ToLower,
	"head": core.Head,
	// 本机条目文件的链接：html/template 默认拦掉 file:// 地址，这里路径来自知识库目录本身，显式标为可信
	"fileurl": func(p string) template.URL { return template.URL((&url.URL{Scheme: "file", Path: p}).String()) },
}).Parse(`<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>codecairn · {{disp .S.Root}}</title>
<style>
:root{--bg:#fafaf8;--fg:#1f2328;--mute:#6a6f76;--line:#e4e4e0;--card:#fff;--accent:#2f6f5e;--warn:#a35a00;--bad:#b42318;--ok:#2f6f5e;--chip:#eef1ee}
@media (prefers-color-scheme:dark){:root{--bg:#16181a;--fg:#e6e6e3;--mute:#9aa0a6;--line:#2c2f33;--card:#1d2023;--accent:#7cc4ae;--warn:#e0a35a;--bad:#ef7a6f;--ok:#7cc4ae;--chip:#262a2d}}
*{box-sizing:border-box}body{margin:0;font:14px/1.55 -apple-system,BlinkMacSystemFont,"PingFang SC","Segoe UI",sans-serif;background:var(--bg);color:var(--fg)}
main{max-width:1180px;margin:0 auto;padding:28px 24px 64px}
h1{font-size:20px;margin:0 0 4px}h2{font-size:15px;margin:28px 0 10px}
.sub{color:var(--mute);font-size:13px}
.cards{display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:10px;margin:18px 0}
.card{background:var(--card);border:1px solid var(--line);border-radius:8px;padding:12px 14px}
.card .n{font-size:22px;font-weight:600}.card .l{color:var(--mute);font-size:12px}
.warn .n{color:var(--warn)}.bad .n{color:var(--bad)}
.box{background:var(--card);border:1px solid var(--line);border-radius:8px;padding:4px 14px}
.box ul{margin:8px 0;padding-left:18px}.box li{margin:4px 0}
.flow{display:grid;grid-template-columns:repeat(4,1fr);gap:10px}
@media (max-width:820px){.flow{grid-template-columns:1fr 1fr}}
.step{background:var(--card);border:1px solid var(--line);border-radius:8px;padding:12px 14px}
.step b{display:block;margin-bottom:2px}.step .n{font-size:20px;font-weight:600}
table{width:100%;border-collapse:collapse;background:var(--card);border:1px solid var(--line);border-radius:8px;overflow:hidden}
th,td{text-align:left;padding:7px 10px;border-bottom:1px solid var(--line);vertical-align:top}
th{font-size:12px;color:var(--mute);font-weight:600;background:var(--bg)}
td.num{text-align:right;font-variant-numeric:tabular-nums}
.chip{display:inline-block;padding:1px 7px;border-radius:10px;background:var(--chip);font-size:12px}
.s-FRESH{color:var(--ok)}.s-TOUCHED{color:var(--accent)}.s-CHANGED,.s-GONE{color:var(--bad);font-weight:600}.s-UNKNOWN{color:var(--warn)}
.draft{color:var(--warn)}
a{color:var(--accent);text-decoration:none}a:hover{text-decoration:underline}
input{font:inherit;padding:6px 10px;border:1px solid var(--line);border-radius:6px;background:var(--card);color:var(--fg);width:280px}
.muted{color:var(--mute)}code{font:12px ui-monospace,SFMono-Regular,Menlo,monospace}
</style>
</head>
<body><main>
<h1>codecairn 知识库</h1>
<div class="sub">{{disp .S.Root}} · 生成于 {{.Now}} · 只在本机，不上传 · 重新生成：<code>codecairn status --html</code></div>

<div class="cards">
  <div class="card"><div class="n">{{len .S.Entries}}</div><div class="l">条目（{{len .S.Packs}} 个包）</div></div>
  <div class="card {{if .NeedsReview}}bad{{end}}"><div class="n">{{len .NeedsReview}}</div><div class="l">需要复核</div></div>
  <div class="card {{if .Drafts}}warn{{end}}"><div class="n">{{len .Drafts}}</div><div class="l">草稿待确认</div></div>
  <div class="card {{if .S.CandidateN}}warn{{end}}"><div class="n">{{.S.CandidateN}}</div><div class="l">候选待核实</div></div>
  <div class="card {{if .S.Proposals}}warn{{end}}"><div class="n">{{len .S.Proposals}}</div><div class="l">核实提议待确认</div></div>
  <div class="card"><div class="n">{{len .S.Sources}}</div><div class="l">来源待沉淀</div></div>
</div>

<h2>流水线</h2>
<div class="flow">
  <div class="step"><b>1 捕获</b><span class="n">{{len .S.Sources}}</span> <span class="muted">个来源等下次沉淀</span>
    <div class="muted">Stop hook 记下的会话和自动记忆</div></div>
  <div class="step"><b>2 沉淀</b>{{if .S.DistillRuns}}<span class="muted">上次 {{ts .S.DistillLast}}<br>累计 {{.S.DistillRuns}} 个来源 → {{.S.DistillItems}} 条候选，${{printf "%.4f" .S.DistillCost}}</span>{{else}}<span class="muted">还没运行过</span>{{end}}</div>
  <div class="step"><b>3 核实</b><span class="n">{{.S.CandidateN}}</span> <span class="muted">条候选{{if .S.Conflicts}}，{{.S.Conflicts}} 条与条目冲突{{end}}</span>
    <div class="muted"><code>codecairn inbox</code></div></div>
  <div class="step"><b>4 入包</b><span class="n">{{len .S.Proposals}}</span> <span class="muted">条核实提议待确认</span>
    <div class="muted"><code>codecairn confirm</code></div></div>
</div>

{{if or .NeedsReview .S.Proposals .Drafts}}
<h2>等你处理</h2>
<div class="box"><ul>
{{range .NeedsReview}}<li><span class="s-{{.Fresh}}">{{.Fresh}}</span> <a href="{{fileurl .Path}}">{{.ID}}</a> {{.Title}} · <code>codecairn check {{.ID}}</code></li>{{end}}
{{range .S.Proposals}}<li>核实提议 <b>{{.ID}}</b>（{{.Created}}）{{if .Note}}：{{.Note}}{{end}} · <code>codecairn confirm {{.ID}}</code></li>{{end}}
{{range .Drafts}}<li><span class="draft">草稿</span> <a href="{{fileurl .Path}}">{{.ID}}</a> {{.Title}}</li>{{end}}
</ul></div>
{{end}}

{{if .S.Candidates}}
<h2>待核实的候选（distill 从会话和记忆里抽出，未核实）</h2>
<table><tr><th>目标条目</th><th>结论</th><th>标记</th><th>证据</th><th>来源卡</th></tr>
{{range $g := .S.Candidates}}{{range .Items}}<tr><td>{{$g.Target}}</td><td>{{.Claim}}</td><td>{{.Tag}}</td><td class="muted">{{.Evidence}}</td><td class="muted"><code>{{.File}}</code></td></tr>{{end}}{{end}}
</table>
{{end}}

{{if .S.Sources}}
<h2>下次沉淀会处理的来源</h2>
<div class="box"><ul>{{range .S.Sources}}<li>{{.Label}} <span class="muted">（{{len .Text}} 字节）</span></li>{{end}}</ul></div>
{{end}}

<h2>全部知识</h2>
<p><input id="q" placeholder="搜索 id、标题、包、类别、状态…" oninput="filter()"> <span class="muted" id="cnt"></span></p>
<table id="t"><tr><th>包</th><th>条目</th><th>类别</th><th>状态</th><th>新鲜度</th><th>核实于</th><th class="num">提示</th><th class="num">提示后打开</th><th class="num">没提示自己打开</th></tr>
{{range .S.Entries}}<tr data-k="{{low .Pack}} {{low .ID}} {{low .Title}} {{.Kind}} {{.Status}} {{low .Fresh}}">
<td>{{.Pack}}</td><td><a href="{{fileurl .Path}}">{{.ID}}</a><div class="muted">{{head .Title 60}}</div></td>
<td><span class="chip">{{.Kind}}</span></td><td class="{{if eq .Status "draft"}}draft{{end}}">{{.Status}}</td>
<td class="s-{{.Fresh}}">{{.Fresh}}{{if not .Anchored}} <span class="muted">（未锚定）</span>{{end}}</td><td>{{.VerifiedAt}}</td>
<td class="num">{{.Hinted}}</td><td class="num">{{.Followed}}</td><td class="num">{{.Organic}}</td></tr>{{end}}
</table>

<h2>提示效果</h2>
<div class="box"><ul>{{range .S.Efficacy}}<li>{{.}}</li>{{end}}</ul></div>
</main>
<script>
function filter(){var q=document.getElementById('q').value.toLowerCase().trim().split(/\s+/),n=0;
document.querySelectorAll('#t tr[data-k]').forEach(function(r){var k=r.getAttribute('data-k'),ok=q.every(function(w){return k.indexOf(w)>=0});r.style.display=ok?'':'none';if(ok)n++});
document.getElementById('cnt').textContent=n+' 条';}
filter();
</script>
</body></html>
`))

// HTML 生成本地网页。
func (s *Status) HTML() (string, error) {
	var b bytes.Buffer
	err := page.Execute(&b, map[string]any{
		"S": s, "NeedsReview": s.NeedsReview(), "Drafts": s.Drafts(), "Now": time.Now().Format("2006-01-02 15:04"),
	})
	return b.String(), err
}
