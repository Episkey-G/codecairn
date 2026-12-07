package claim

import (
	"path/filepath"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/install"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"github.com/Episkey-G/codecairn/internal/scaffold"
)

// Auto 自动认领待认领的仓库，不再问人（用户配置 auto_kb: off 时不做）：
//
//	某个库已经认这个组织（登记过同组织的仓库，或写在 remotes 里），且只有它认 → 归到那个库
//	谁都不认的新组织（比如个人 GitHub）→ 在默认知识库旁边按组织新建一个独立的知识库（codecairn-<组织>），
//	                                     登记进用户配置，再归进去；公司的知识和别处的项目互不混
//	没有 remote 的本地仓库 → 不动（不知道它属于谁）
//
// 新建的库是 git 仓库，包名取仓库所属的项目；撤回就是删掉那个目录和用户配置里的那一项。返回给人看的说明。
func Auto(uc core.UserConfig) []string {
	if !uc.AutoKB {
		return nil
	}
	var msgs []string
	for _, r := range Pending(uc) {
		if r.Owner == "" {
			continue
		}
		var hits []core.WorkspaceRef
		for _, w := range uc.Workspaces {
			for _, o := range core.Owners(w) {
				if o == r.Owner {
					hits = append(hits, w)
					break
				}
			}
		}
		if len(hits) > 1 {
			continue // 两个库都认这个组织：不猜
		}
		var ref core.WorkspaceRef
		if len(hits) == 1 {
			ref = hits[0]
		} else {
			made, err := newOrgKB(uc, r)
			if err != nil {
				msgs = append(msgs, "按组织新建知识库失败（"+r.Owner+"）："+err.Error())
				continue
			}
			ref = made
			msgs = append(msgs, "新组织 "+r.Owner+"：新建知识库 "+core.Display(ref.Root))
			uc = core.LoadUserConfig()
		}
		ws, err := core.NewWorkspace(ref.Root, nil)
		if err != nil {
			msgs = append(msgs, err.Error())
			continue
		}
		name, moved, err := To(ws, r.Path)
		if err != nil {
			msgs = append(msgs, err.Error())
			continue
		}
		commitKB(ws, "codecairn claim: 自动登记仓库 "+name)
		msgs = append(msgs, "自动归类 "+core.Display(r.Path)+" → "+ref.Name+"（"+name+"，"+itoa(moved)+" 次会话下次沉淀）")
	}
	return msgs
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

// newOrgKB 给新组织建知识库：放在第一个已登记知识库的旁边（没有就在 ~ 下），目录 codecairn-<组织>。
func newOrgKB(uc core.UserConfig, r Repo) (core.WorkspaceRef, error) {
	org := r.Owner
	if i := strings.LastIndex(org, "/"); i >= 0 {
		org = org[i+1:]
	}
	name := core.Slug(org)
	if name == "" {
		return core.WorkspaceRef{}, core.Errorf("组织名 %s 不能用作目录名", r.Owner)
	}
	parent := core.ExpandUser("~")
	if len(uc.Workspaces) > 0 {
		parent = filepath.Dir(uc.Workspaces[0].Root)
	}
	for _, w := range uc.Workspaces {
		if w.Name == name {
			name = "org-" + name
		}
	}
	root := filepath.Join(parent, "codecairn-"+core.Slug(org))
	pack := core.Slug(filepath.Base(r.Path))
	if pack == "" {
		pack = "main"
	}
	if !core.IsFile(filepath.Join(root, core.ConfigName)) {
		if _, err := scaffold.InitDesc(root, pack, scaffold.PackDesc(pack, "")); err != nil {
			return core.WorkspaceRef{}, err
		}
		ws, err := core.NewWorkspace(root, nil)
		if err != nil {
			return core.WorkspaceRef{}, err
		}
		_ = ws.AddPackNaming(pack, ws.NewPrefix(pack))
		if !gitx.IsRepo(root) {
			gitx.Run(root, "init", "-q")
		}
		ledger.Journal(ws, "", "init", pack, "agent", "按组织 "+r.Owner+" 自动新建知识库")
		commitKB(ws, "codecairn: 按组织 "+r.Owner+" 自动新建知识库")
		install.LinkSkills(ws, []string{pack})
	}
	if err := core.AddWorkspace(name, root, []string{r.Owner}); err != nil {
		return core.WorkspaceRef{}, err
	}
	return core.WorkspaceRef{Name: name, Root: core.RealPath(root), Remotes: []string{r.Owner}}, nil
}

// commitKB 把知识库里的改动提交一次（只在它是 git 仓库时；没配 git 身份时用 codecairn）。
func commitKB(ws *core.Workspace, msg string) {
	root := ws.Root
	if !gitx.IsRepo(root) || gitx.TopLevel(root) != core.RealPath(root) {
		return
	}
	gitx.Run(root, "add", "-A")
	if r := gitx.Run(root, "commit", "-q", "--no-verify", "-m", msg); !r.OK() {
		gitx.Run(root, "-c", "user.name=codecairn", "-c", "user.email=codecairn@localhost", "commit", "-q", "--no-verify", "-m", msg)
	}
}
