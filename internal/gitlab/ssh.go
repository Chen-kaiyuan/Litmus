// SSH 数据源通道（M7 代码分析）：部署服务器到 GitLab 的 HTTPS 443/80 被网段 ACL 拦截、
// 但 SSH 端口可达的环境，用只读 deploy key 经 git 协议拉 MR/分支数据（免 REST API/token）。
// 已实测验证的 GitLab 机制（照此实现，勿改设计）：
//   - refs/merge-requests/<iid>/merge 为 GitLab 维护的预合并 ref，其 merge commit 的
//     parents 恒为 [target 分支头, MR source 头]（顺序固定：p0=target、p1=source）
//   - MR 净变更 = git diff p0 p1（等价 REST changes）
//   - MR 元信息取 p1（source 头）的 commit 作者与标题（commit 首行近似 MR 标题）
//
// 分支输入形态（FetchBranchBySSH）定界思想同 gitlab-mr-review 技能：BASE 取
// merge-base(默认分支, 目标分支) 而非默认分支头——默认分支已前进时直接 diff 头部会把
// 默认分支新改动误入审查范围（或退化成空 diff），从 merge-base 起算 = 三点语义。
package gitlab

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// SSHFetchConfig 代码分析 SSH 数据源通道配置（config.yaml gitlab.ssh_base_url /
// gitlab.ssh_key_path 注入；为空 = 通道关闭）。仅代码分析的 MR 拉取消费本配置（通道
// 选择见 service/codeanalysis.go），是独立子能力：不参与同步启停判定、不进 settings
// 种子（静态配置，config.yaml 改动需重启生效）。适用场景：服务器到 GitLab HTTPS 不通
// 但 SSH 可达；deploy key 需在目标 GitLab 项目授权（只读即可）。
type SSHFetchConfig struct {
	// BaseURL SSH 协议根地址（形如 ssh://git@gitlab.example.com:22222），与项目路径
	// 拼接成远端地址：BaseURL + /group/proj.git；测试可传本地 bare 仓库路径形态
	BaseURL string
	// KeyPath 只读 deploy key 私钥路径（支持 ~/ 前缀，按当前用户主目录展开）
	KeyPath string
}

// Configured 通道是否配置完整（两字段均非空；缺任一即视为关闭）。
func (c SSHFetchConfig) Configured() bool {
	return c.BaseURL != "" && c.KeyPath != ""
}

// FetchMRBySSH 经 SSH 拉取 MR 数据，返回对齐 REST 通道的 MergeRequest/MRDiffs 结构
// （供代码分析 service 无差别复用）。流程（本地临时仓库，defer 清理）：
//  1. git fetch --depth=2 refs/merge-requests/<iid>/merge（GitLab 预合并 ref）
//  2. merge commit parents 解析：p0=target 分支头、p1=MR source 头
//  3. 净变更 git diff p0 p1（按文件切分 patch；单文件 500KB 内部截断、64MB 总量上限）
//  4. 元信息 git log p1（作者/标题——commit 首行近似 MR 标题；State 无 SSH 来源恒空）
//  5. 分支推导：ls-remote HEAD 得默认分支名+sha，p0 与 HEAD sha 相等则 target=默认
//     分支名（否则 p0 短 sha）；source 不枚举远端分支名（逐分支匹配太重），直接用
//     p1 短 sha
//
// merge ref 不可用（部分 GitLab 版本禁用）时回退探测 head ref：head 可拉通说明 MR 存在
// 但 parents 无从推导 → 返回明确错误。projectPath 形如 group/proj（调用方从完整 MR URL
// 解析，本函数不做定位；纯 IID 输入模式不适用）。
func FetchMRBySSH(ctx context.Context, cfg SSHFetchConfig, projectPath string, mrIID int64) (MergeRequest, MRDiffs, error) {
	if !cfg.Configured() {
		return MergeRequest{}, MRDiffs{}, errors.New("SSH 通道未配置（ssh_base_url/ssh_key_path 均须非空）")
	}
	if projectPath == "" || mrIID <= 0 {
		return MergeRequest{}, MRDiffs{}, fmt.Errorf("SSH 拉取参数非法（项目路径与 MR IID 必填，got %q / %d）", projectPath, mrIID)
	}
	dir, err := os.MkdirTemp("", "litmus-mr-ssh-*")
	if err != nil {
		return MergeRequest{}, MRDiffs{}, fmt.Errorf("创建 SSH 拉取临时目录失败: %w", err)
	}
	defer os.RemoveAll(dir)

	g := &sshRepo{dir: dir, remote: remoteURL(cfg.BaseURL, projectPath), keyPath: expandHome(cfg.KeyPath)}
	if _, err := g.run(ctx, "init"); err != nil {
		return MergeRequest{}, MRDiffs{}, err
	}
	if _, err := g.run(ctx, "remote", "add", "origin", g.remote); err != nil {
		return MergeRequest{}, MRDiffs{}, err
	}
	if err := g.fetchMRRefs(ctx, mrIID); err != nil {
		return MergeRequest{}, MRDiffs{}, err
	}
	// merge commit parents：p0=target 分支头、p1=MR source 头（GitLab 顺序约定）
	out, err := g.run(ctx, "log", "-1", "--format=%P", "mrmerge")
	if err != nil {
		return MergeRequest{}, MRDiffs{}, err
	}
	parents := strings.Fields(strings.TrimSpace(out))
	if len(parents) < 2 {
		return MergeRequest{}, MRDiffs{}, fmt.Errorf("merge commit parents 解析失败（期望两个 parent，实际 %q）", strings.TrimSpace(out))
	}
	p0, p1 := parents[0], parents[1]

	mr := MergeRequest{IID: mrIID, WebURL: sshWebURL(cfg.BaseURL, projectPath, mrIID)}
	if mr.Author, mr.Title, err = g.commitMeta(ctx, p1); err != nil {
		return MergeRequest{}, MRDiffs{}, err
	}
	if mr.TargetBranch, mr.SourceBranch, err = g.branches(ctx, p0, p1); err != nil {
		return MergeRequest{}, MRDiffs{}, err
	}
	diffs, err := g.mrDiffs(ctx, p0, p1)
	if err != nil {
		return MergeRequest{}, MRDiffs{}, err
	}
	return mr, diffs, nil
}

// branchFetchDepth 分支形态 fetch 深度（默认分支与目标分支各拉最近 500 层历史，保证
// 典型分叉的 merge-base 命中；更深分叉报错提示拆小分析范围）。
const branchFetchDepth = 500

// FetchBranchBySSH 经 SSH 拉取「分支 vs 基线分支」的变更数据（分支输入形态），返回
// 对齐 REST 通道的 MergeRequest/MRDiffs 结构（供代码分析 service 无差别复用）。定界
// 语义（见文件头）：BASE 取 merge-base(基线, 分支) = 三点语义 git diff base...branch，
// 不受基线分支后续前进影响。baseBranch 为空串时基线 = 仓库默认分支（ls-remote HEAD
// 推导）；非空时直接用指定基线（版本线仓库如 version/x.y.z 平行分支与 main 无共同
// 历史，可指定上一版本分支为基线）。流程（本地临时仓库，defer 清理）：
//  1. 基线分支：显式指定直接用；否则 ls-remote --symref HEAD 取默认分支名
//  2. git fetch --depth=500 一次拉基线分支与目标分支两 ref（本地名 default/src）
//  3. merge-base 定基点（浅层内无交点 → 报错：分叉过深或无共同历史，版本线仓库提示指定基线）
//  4. 净变更 git diff <merge-base> <src>（按文件切分 patch；单文件 500KB 内部截断、
//     64MB 总量上限）
//  5. 元信息 git log src（作者/标题——分支头 commit 近似变更主题）
//
// 返回的 MergeRequest.IID=0（分支形态标记，无 MR 概念）；SourceBranch=branch、
// TargetBranch=基线分支名；WebURL 拼分支 tree 页地址。projectPath 形如 group/proj
// （调用方从分支 URL 解析，本函数不做定位；纯 IID 输入模式不适用）。
func FetchBranchBySSH(ctx context.Context, cfg SSHFetchConfig, projectPath, branch, baseBranch string) (MergeRequest, MRDiffs, error) {
	if !cfg.Configured() {
		return MergeRequest{}, MRDiffs{}, errors.New("SSH 通道未配置（ssh_base_url/ssh_key_path 均须非空）")
	}
	if projectPath == "" || branch == "" {
		return MergeRequest{}, MRDiffs{}, fmt.Errorf("SSH 拉取参数非法（项目路径与分支名必填，got %q / %q）", projectPath, branch)
	}
	dir, err := os.MkdirTemp("", "litmus-branch-ssh-*")
	if err != nil {
		return MergeRequest{}, MRDiffs{}, fmt.Errorf("创建 SSH 拉取临时目录失败: %w", err)
	}
	defer os.RemoveAll(dir)

	g := &sshRepo{dir: dir, remote: remoteURL(cfg.BaseURL, projectPath), keyPath: expandHome(cfg.KeyPath)}
	if _, err := g.run(ctx, "init"); err != nil {
		return MergeRequest{}, MRDiffs{}, err
	}
	if _, err := g.run(ctx, "remote", "add", "origin", g.remote); err != nil {
		return MergeRequest{}, MRDiffs{}, err
	}
	base := strings.TrimSpace(baseBranch)
	if base == "" {
		defBranch, _, err := g.defaultBranch(ctx)
		if err != nil {
			return MergeRequest{}, MRDiffs{}, fmt.Errorf("取默认分支失败（仓库不可达或 SSH 无访问权限）: %w", err)
		}
		if defBranch == "" {
			return MergeRequest{}, MRDiffs{}, errors.New("默认分支解析失败（ls-remote 未返回 HEAD symref）")
		}
		base = defBranch
	}
	if err := g.fetchBranchRefs(ctx, base, branch); err != nil {
		return MergeRequest{}, MRDiffs{}, err
	}
	// merge-base 定界基点：无输出（浅层内无交点，退出码非 0）→ 报错：分叉过深或版本线
	// 仓库无共同历史（此时应在发起时指定基线分支）
	out, err := g.run(ctx, "merge-base", "default", "src")
	if err != nil {
		return MergeRequest{}, MRDiffs{}, fmt.Errorf("分支与基线分支（%q）在浅层历史内无交点：分叉超出 depth=%d，或两分支无共同历史（版本线仓库请在发起时指定基线分支）", base, branchFetchDepth)
	}
	baseSha := strings.TrimSpace(out)

	mr := MergeRequest{IID: 0, SourceBranch: branch, TargetBranch: base, WebURL: sshBranchWebURL(cfg.BaseURL, projectPath, branch)}
	if mr.Author, mr.Title, err = g.commitMeta(ctx, "src"); err != nil {
		return MergeRequest{}, MRDiffs{}, err
	}
	diffs, err := g.mrDiffs(ctx, baseSha, "src")
	if err != nil {
		return MergeRequest{}, MRDiffs{}, err
	}
	return mr, diffs, nil
}

// fetchBranchRefs 一次 fetch 基线分支与目标分支两 ref（本地名 default/src，深度
// branchFetchDepth）；失败时区分原因：目标/基线分支在远端查无（ls-remote 探测）→ 报
// 「不存在或无权限」；探测失败（网络等）或分支存在 → 保留原 fetch 错误（仓库级，stderr
// 摘要已在错误内）。
func (g *sshRepo) fetchBranchRefs(ctx context.Context, defBranch, branch string) error {
	_, err := g.run(ctx, "fetch", "--depth="+strconv.Itoa(branchFetchDepth), "origin",
		"refs/heads/"+defBranch+":default", "refs/heads/"+branch+":src")
	if err == nil {
		return nil
	}
	for _, ref := range []struct{ name, label string }{{defBranch, "基线分支"}, {branch, "分支"}} {
		if out, lerr := g.run(ctx, "ls-remote", "--heads", g.remote, "refs/heads/"+ref.name); lerr == nil && strings.TrimSpace(out) == "" {
			return fmt.Errorf("%s %q 不存在或 SSH 无访问权限: %w", ref.label, ref.name, err)
		}
	}
	return err
}

// fetchMRRefs 拉取 MR 的 merge ref（预合并提交）；失败时回退 head ref 探测：
//   - head 可拉通 → MR 存在但 merge ref 缺失，parents 无从推导 target → 明确报错
//   - head 也拉不通 → MR 不存在或 SSH 无访问权限（网络/鉴权错误在两次 fetch 的 stderr）
func (g *sshRepo) fetchMRRefs(ctx context.Context, mrIID int64) error {
	_, mergeErr := g.run(ctx, "fetch", "--depth=2", "origin", mrMergeRef(mrIID)+":mrmerge")
	if mergeErr == nil {
		return nil
	}
	if _, headErr := g.run(ctx, "fetch", "--depth=1", "origin", mrHeadRef(mrIID)+":mrhead"); headErr == nil {
		return fmt.Errorf("merge ref 不可用且无法推导 target（GitLab 未提供 %s，可能被禁用）: %w",
			mrMergeRef(mrIID), mergeErr)
	}
	return fmt.Errorf("拉取 MR refs 失败（!%d 不存在或 SSH 无访问权限）: %w", mrIID, mergeErr)
}

// sshRepo SSH 拉取的本地临时仓库执行器：所有 git 命令在 dir 内执行，统一注入
// GIT_SSH_COMMAND（deploy key + 禁交互；对非 ssh 远端 git 会忽略，测试传本地路径
// 天然跳过真实 SSH）与 GIT_TERMINAL_PROMPT=0；命令失败时 stderr 摘要捕获进错误。
type sshRepo struct {
	dir     string
	remote  string
	keyPath string
}

// run 执行单条 git 命令并返回 stdout（错误附 stderr 摘要；ctx 取消/超时透传）。
func (g *sshRepo) run(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = g.dir
	cmd.Env = append(os.Environ(),
		"GIT_SSH_COMMAND="+fmt.Sprintf("ssh -i %q -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new", g.keyPath),
		"GIT_TERMINAL_PROMPT=0",
	)
	out, err := cmd.Output()
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", fmt.Errorf("git %s 执行中断: %w", args[0], ctxErr)
		}
		detail := ""
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			detail = snippet(string(ee.Stderr))
		}
		if detail != "" {
			return "", fmt.Errorf("git %s 失败: %s", strings.Join(args, " "), detail)
		}
		return "", fmt.Errorf("git %s 失败: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}

// commitMeta 取 commit 的作者与标题（--format=%an%n%s：首行作者、次行标题）。
func (g *sshRepo) commitMeta(ctx context.Context, sha string) (author, subject string, err error) {
	out, err := g.run(ctx, "log", "-1", "--format=%an%n%s", sha)
	if err != nil {
		return "", "", err
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) < 2 || lines[0] == "" || lines[1] == "" {
		return "", "", fmt.Errorf("MR 元信息解析失败（作者/标题缺失）: %q", snippet(out))
	}
	return lines[0], lines[1], nil
}

// branches 推导 MR 分支：target 用 ls-remote --symref HEAD 匹配（p0 与远端 HEAD sha
// 相等 → 默认分支名，否则 p0 短 sha）；source 不枚举远端分支名，直接用 p1 短 sha。
func (g *sshRepo) branches(ctx context.Context, p0, p1 string) (target, source string, err error) {
	source = shortSHA(p1)
	defBranch, headSHA, err := g.defaultBranch(ctx)
	if err != nil {
		return "", "", err
	}
	target = shortSHA(p0)
	if defBranch != "" && headSHA == p0 {
		target = defBranch
	}
	return target, source, nil
}

// defaultBranch ls-remote --symref HEAD 取默认分支名与头 sha（bare HEAD 符号引用的
// 分支；MR target 推导与分支形态定界共用）。
func (g *sshRepo) defaultBranch(ctx context.Context) (name, headSHA string, err error) {
	out, err := g.run(ctx, "ls-remote", "--symref", g.remote, "HEAD")
	if err != nil {
		return "", "", err
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
			if fields := strings.Fields(rest); len(fields) > 0 {
				name = fields[0]
			}
			continue
		}
		if fields := strings.Fields(line); len(fields) == 2 && fields[1] == "HEAD" {
			headSHA = fields[0]
		}
	}
	return name, headSHA, nil
}

// mrDiffs 拉取 MR 净变更（git diff p0 p1）并切分为按文件 patch：统计全量文件数/行数，
// 单文件超 500KB 内部截断、保留内容超 64MB 安全上限仅计数（语义对齐 REST 通道，
// 阈值复用 patches.go）。
func (g *sshRepo) mrDiffs(ctx context.Context, p0, p1 string) (MRDiffs, error) {
	text, err := g.run(ctx, "diff", p0, p1)
	if err != nil {
		return MRDiffs{}, err
	}
	return accumulateMRDiffs(splitUnifiedDiff(text)), nil
}

// remoteURL 拼远端地址：BaseURL（ssh://git@host:port 或本地路径）+ /项目路径.git。
func remoteURL(baseURL, projectPath string) string {
	return strings.TrimSuffix(baseURL, "/") + "/" + strings.TrimPrefix(projectPath, "/") + ".git"
}

// mrMergeRef / mrHeadRef GitLab MR 的两种 git ref（merge=预合并提交、head=source 头）。
func mrMergeRef(mrIID int64) string {
	return "refs/merge-requests/" + strconv.FormatInt(mrIID, 10) + "/merge"
}

func mrHeadRef(mrIID int64) string {
	return "refs/merge-requests/" + strconv.FormatInt(mrIID, 10) + "/head"
}

// sshWebURL 拼展示用 MR 页面地址：https://<host>/<path>/-/merge_requests/<iid>（host 从
// BaseURL 提取并去端口——SSH 端口≠web 端口；本地路径形态无 host 返回空串）。
func sshWebURL(baseURL, projectPath string, mrIID int64) string {
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" {
		return ""
	}
	return "https://" + u.Hostname() + "/" + strings.TrimPrefix(projectPath, "/") +
		"/-/merge_requests/" + strconv.FormatInt(mrIID, 10)
}

// sshBranchWebURL 拼展示用分支页面地址：https://<host>/<path>/-/tree/<branch>（host 从
// BaseURL 提取并去端口——SSH 端口≠web 端口；本地路径形态无 host 返回空串）。
func sshBranchWebURL(baseURL, projectPath, branch string) string {
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" {
		return ""
	}
	return "https://" + u.Hostname() + "/" + strings.TrimPrefix(projectPath, "/") +
		"/-/tree/" + branch
}

// shortSHA 完整 sha 截前 8 位作分支名展示（target/source 匹配不上分支名时的兜底）。
func shortSHA(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// expandHome 展开 ~ 前缀私钥路径（~ 或 ~/x → 当前用户主目录下）。
func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(p, "~"), "/"))
		}
	}
	return p
}
