package cli

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/gaps"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"github.com/Episkey-G/codecairn/internal/scaffold"
)

// gapsCmd：codecairn gaps [--days N] [--min N] [--json] | gaps draft <编号> <包>/<id> --kind K [--repo R --path P --title T --name N]
func gapsCmd(rest []string, root string, env *Env) (int, error) {
	a, err := parse(rest, []string{"json", "force"}, []string{"days", "min", "kind", "repo", "path", "title", "name"})
	if err != nil {
		return 0, err
	}
	ws, _, err := open(root)
	if err != nil {
		return 0, err
	}
	if len(a.pos) > 0 && a.pos[0] == "draft" {
		return 0, gapsDraft(ws, a, env)
	}
	if len(a.pos) > 0 {
		return 0, core.Errorf("用法：gaps [--days N] [--min N] [--json] | gaps draft <编号> <包>/<id> --kind <种类> [--repo 仓库 --path 路径]")
	}
	o := gaps.Options{}
	if v := a.vals["days"]; v != "" {
		if o.Days, err = strconv.Atoi(v); err != nil {
			return 0, core.Errorf("--days 要是整数")
		}
	}
	if v := a.vals["min"]; v != "" {
		if o.MinSessions, err = strconv.Atoi(v); err != nil {
			return 0, core.Errorf("--min 要是整数")
		}
	}
	r := gaps.Build(ws, time.Now(), o)
	if a.bools["json"] {
		b, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return 0, err
		}
		env.out(string(b))
		return 0, nil
	}
	for _, l := range r.Text(env.Prog) {
		env.out(l)
	}
	return 0, nil
}

// gapsDraft 把一组新主题候选（或一类没有知识的提问）建成一条草稿条目：
// 说法放进“待核实”一节，用户问过的原话放进“用户这样问过”，status: draft，等人或 Agent 核实后再改成 verified。
func gapsDraft(ws *core.Workspace, a *args, env *Env) error {
	if len(a.pos) != 3 || !strings.Contains(a.pos[2], "/") || a.vals["kind"] == "" {
		return core.Errorf("用法：gaps draft <编号> <包>/<id> --kind <op|troubleshoot|change|pitfall|flow|service|data|fact> [--repo 仓库 --path 路径] [--title 标题] [--name 短名]")
	}
	key := a.pos[1]
	var extra strings.Builder
	var triggers []string
	if t := gaps.FindTopic(ws, key); t != nil {
		fmt.Fprintf(&extra, "## 待核实（%d 张候选卡提到，分诊时找不到条目放）\n\n", t.Cards)
		for _, c := range t.Claims {
			fmt.Fprintf(&extra, "- %s\n", c)
		}
	} else if g := findGap(ws, key); g != nil {
		fmt.Fprintf(&extra, "## 用户这样问过（%d 个会话，知识库里当时没有）\n\n", g.Sessions)
		for _, q := range g.Questions {
			fmt.Fprintf(&extra, "- %s\n", q)
		}
		triggers = g.Terms
	} else {
		return core.Errorf("没有编号为 %s 的新主题或知识缺口（codecairn gaps 列出编号）", key)
	}
	pack, id, _ := strings.Cut(a.pos[2], "/")
	var paths []string
	for _, p := range strings.Split(a.vals["path"], ",") {
		if p = strings.TrimSpace(p); p != "" {
			paths = append(paths, p)
		}
	}
	p, notes, err := scaffold.New(ws, scaffold.NewOptions{Pack: pack, ID: id, Kind: a.vals["kind"], Title: a.vals["title"],
		Name: a.vals["name"], Force: a.bools["force"], Repo: a.vals["repo"], Paths: paths, Extra: extra.String()})
	if err != nil {
		return err
	}
	index.Refresh(ws)
	ledger.Journal(ws, "", "draft", id, "", "从 codecairn gaps 的 "+key+" 建草稿（包 "+pack+"）")
	env.out("新建草稿 " + core.Display(p))
	if len(triggers) > 0 {
		env.out("  提问里共有的词（挑能代表这件事的放进 triggers）：" + strings.Join(triggers, "、"))
	}
	for _, n := range notes {
		env.out("  " + n)
	}
	return nil
}

func findGap(ws *core.Workspace, key string) *gaps.Gap {
	r := gaps.Build(ws, time.Now(), gaps.Options{})
	for _, g := range append(r.Missing, r.Routing...) {
		if g.Key == key {
			return g
		}
	}
	for _, g := range gaps.Clusters(gaps.Load(ws), time.Time{}, 1) {
		if g.Key == key {
			return g
		}
	}
	return nil
}
