package schedule

import (
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/i18n"
)

// 只读本仓库 .git/config，不接受共享的 codecairn.yml 或全局 Git 配置代替用户授权。
const syncKey = "codecairn.syncTarget"

type pushTarget struct {
	branch, remote, ref, upstream, head, key string
}

func (t pushTarget) String() string {
	return t.branch + " → " + t.remote + "/" + strings.TrimPrefix(t.ref, "refs/heads/")
}

func currentTarget(root string) (pushTarget, error) {
	var t pushTarget
	b := gitx.Run(root, "symbolic-ref", "-q", "HEAD")
	if !b.OK() {
		return t, core.Errorf("%s", i18n.T("请先切换到要同步的本地分支", "Check out a local branch first"))
	}
	branch := strings.TrimSpace(b.Stdout)
	r := gitx.Run(root, "for-each-ref", "--format=%(upstream:remotename) %(upstream:remoteref) %(upstream) %(objectname)", branch)
	fields := strings.Fields(r.Stdout)
	if !r.OK() || len(fields) != 4 || fields[0] == "." || !strings.HasPrefix(fields[1], "refs/heads/") || !gitx.RefExists(root, fields[2]) {
		return t, core.Errorf("%s", i18n.T("当前分支没有可用的远端跟踪分支，请先用 git branch -vv 检查并设置上游", "Set a remote upstream first (check git branch -vv)"))
	}
	t.branch = strings.TrimPrefix(branch, "refs/heads/")
	t.remote, t.ref, t.upstream, t.head = fields[0], fields[1], fields[2], fields[3]
	urls := gitx.Run(root, "remote", "get-url", "--push", "--all", "--", t.remote)
	url := strings.TrimSuffix(urls.Stdout, "\n")
	if !urls.OK() || url == "" || strings.Contains(url, "\n") {
		return t, core.Errorf("%s", i18n.T("远端须配置唯一的推送地址", "Expected exactly one push URL"))
	}
	// 地址可能含凭据，不打印也不复制到设置中。
	t.key = fmt.Sprintf("%s %s %s %x", t.branch, t.remote, t.ref, sha256.Sum256([]byte(url)))
	return t, nil
}

func syncSetting(root string) (string, error) {
	if !gitx.IsRepo(root) {
		return "", nil
	}
	r := gitx.Run(root, "config", "--local", "--get", syncKey)
	if r.Code == 1 {
		return "", nil
	}
	if !r.OK() {
		return "", core.Errorf("%s", i18n.T("无法读取本地 Git 同步设置", "Cannot read local Git sync settings"))
	}
	return strings.TrimSpace(r.Stdout), nil
}

// Sync 设置本机偏好或执行一次推送。on 和 status 都只读本地跟踪引用，不连接远端。
func Sync(root, action string) (string, error) {
	if !gitx.IsRepo(root) || core.RealPath(gitx.TopLevel(root)) != core.RealPath(root) {
		return "", core.Errorf("%s", i18n.T("知识库根目录必须是独立的 Git 仓库", "The knowledge base must be a Git repository root"))
	}
	key, err := syncSetting(root)
	if err != nil {
		return "", err
	}
	if action == "off" {
		if key != "" && !gitx.Run(root, "config", "--local", "--unset-all", syncKey).OK() {
			return "", core.Errorf("%s", i18n.T("无法关闭同步", "Could not disable sync"))
		}
		return i18n.T("远程同步已关闭", "Remote sync is off"), nil
	}
	if action == "now" && key == "" {
		return "", core.Errorf("%s", i18n.T("同步已关闭，请先运行 codecairn sync on", "Sync is off. Run codecairn sync on first"))
	}
	t, err := currentTarget(root)
	if err != nil {
		if action == "status" && key == "" {
			return i18n.T("远程同步已关闭。", "Remote sync is off. ") + err.Error(), nil
		}
		return "", err
	}
	if action != "on" && key != "" && key != t.key {
		return "", core.Errorf(i18n.T("分支、上游或推送地址已变，暂停同步。检查 %s 后可用 codecairn sync on 重新授权", "Sync paused. Branch, upstream or URL changed. Check %s before running codecairn sync on again"), t)
	}
	if action == "now" {
		// 固定已核对的提交和目标引用，忽略 push.default、额外的 push refspec 和自动跟随标签。
		r := gitx.Run(root, "push", "--porcelain", "--no-follow-tags", "--recurse-submodules=no", "--", t.remote, t.head+":"+t.ref)
		if !r.OK() {
			if strings.Contains(r.Stdout, "[rejected]") {
				return "", core.Errorf(i18n.T("%s 推送被拒绝，请先检查并处理远端分支的改动", "Push rejected for %s. Reconcile remote changes first"), t)
			}
			return "", core.Errorf(i18n.T("%s 推送失败，请检查网络、Git 凭据和远端权限", "Push to %s failed. Check connectivity, Git credentials and permissions"), t)
		}
		return fmt.Sprintf(i18n.T("已同步 %s (%s)", "Synced %s (%s)"), t, t.head[:12]), nil
	}
	counts := gitx.Run(root, "rev-list", "--left-right", "--count", t.head+"..."+t.upstream)
	n := strings.Fields(counts.Stdout)
	if !counts.OK() || len(n) != 2 {
		return "", core.Errorf("%s", i18n.T("无法比较分支", "Cannot compare branches"))
	}
	if action == "on" {
		if !gitx.Run(root, "config", "--local", "--replace-all", syncKey, t.key).OK() {
			return "", core.Errorf("%s", i18n.T("无法保存同步设置", "Could not save sync settings"))
		}
		key = t.key
	}
	state := i18n.T("关闭", "off")
	if key != "" {
		state = i18n.T("开启", "on")
	}
	msg := fmt.Sprintf(i18n.T("远程同步%s，%s。按本地跟踪记录，领先 %s 个提交，落后 %s 个提交。", "Remote sync %s, %s. Local tracking data: %s ahead, %s behind."), state, t, n[0], n[1])
	if action == "on" {
		msg += i18n.T(" 下次成功巡检会推送该分支全部未推送的提交，包括已有提交。", " The next successful scheduled run will push all pending commits, including existing ones.")
	}
	return msg, nil
}
