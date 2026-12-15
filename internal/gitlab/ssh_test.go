package gitlab

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// SSH 数据源通道测试：本地 bare 仓库模拟 GitLab（BaseURL 指向本地路径——remote 为
// 本地路径时 git 天然忽略 GIT_SSH_COMMAND，无需真实 SSH/deploy key 即可全链路跑通）。
// 仓库形态对齐真实 GitLab：main 为默认分支（bare HEAD 指向它），feature 在 main 之上
// 改写 README（作者/标题固定），预合并提交（parents=[main 头, feature 头]）推到
// refs/merge-requests/1/merge。

// gitRun 测试内执行 git（固定作者 karl，失败 fatal 附完整输出）。
func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=karl", "GIT_AUTHOR_EMAIL=karl@example.com",
		"GIT_COMMITTER_NAME=karl", "GIT_COMMITTER_EMAIL=karl@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s 失败: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// sshGitFixture 模拟 GitLab 的本地 bare 仓库：
//   - root 充当 SSH BaseURL（拼接 /karl/litmus.git 得远端地址）
//   - MR !1：完整 merge ref（预合并提交，parents=[main 头, feature 头]）
//   - MR !2：仅 head ref（merge ref 缺失用例）
//   - MR !3：merge ref 指向单 parent 提交（parents 解析失败用例）
//   - sourceFull：feature 头完整 sha（SourceBranch 期望值为其前 8 位）
type sshGitFixture struct {
	root, bare, work string
	sourceFull       string
}

// newSSHGitFixture 构造上述仓库；bigLines>0 时 feature 提交额外追加超行数文件
//（截断用例）。main 分支不含预合并提交（对齐真实 GitLab：merge ref 独立存在）。
func newSSHGitFixture(t *testing.T, bigLines int) *sshGitFixture {
	t.Helper()
	root := t.TempDir()
	bare := filepath.Join(root, "karl", "litmus.git")
	if err := os.MkdirAll(filepath.Dir(bare), 0o755); err != nil {
		t.Fatalf("建 bare 父目录失败: %v", err)
	}
	gitRun(t, "", "init", "--bare", bare)
	// bare HEAD 指向 main：对齐 GitLab 默认分支语义（ls-remote HEAD 返回 main+sha）
	gitRun(t, bare, "symbolic-ref", "HEAD", "refs/heads/main")

	work := t.TempDir()
	gitRun(t, work, "init")
	gitRun(t, work, "symbolic-ref", "HEAD", "refs/heads/main")
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(work, name), []byte(content), 0o644); err != nil {
			t.Fatalf("写 %s 失败: %v", name, err)
		}
	}
	write("README.md", "初始内容\n")
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "初始提交")
	gitRun(t, work, "checkout", "-b", "feature")
	write("README.md", "重构后的内容\n")
	if bigLines > 0 {
		write("big.txt", strings.Repeat("填充行\n", bigLines))
	}
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "重构登录服务并修复并发计数")
	sourceFull := strings.TrimSpace(gitRun(t, work, "rev-parse", "feature"))

	// 预合并提交：从 main 拉临时分支 merge feature（parents=[main 头, feature 头]），
	// 推到 MR !1 的 merge ref；main 保持原样推送
	gitRun(t, work, "checkout", "-b", "mrpreview", "main")
	gitRun(t, work, "merge", "--no-ff", "feature", "-m", "预合并 feature")
	gitRun(t, work, "push", bare, "mrpreview:refs/merge-requests/1/merge")
	gitRun(t, work, "push", bare, "main")
	// MR !2 仅 head ref；MR !3 的 merge ref 直接指向 feature 头（单 parent）
	gitRun(t, work, "push", bare, "feature:refs/merge-requests/2/head")
	gitRun(t, work, "push", bare, "feature:refs/merge-requests/3/merge")
	return &sshGitFixture{root: root, bare: bare, work: work, sourceFull: sourceFull}
}

// localSSHCfg 指向本地 bare 的通道配置（KeyPath 任意非空即满足 Configured，本地路径
// remote 不走 ssh）。
func localSSHCfg(f *sshGitFixture) SSHFetchConfig {
	return SSHFetchConfig{BaseURL: f.root, KeyPath: "/dev/null"}
}

// TestSSHFetchConfigured 通道配置完整性判定（两字段均非空才开启）。
func TestSSHFetchConfigured(t *testing.T) {
	if (SSHFetchConfig{}).Configured() {
		t.Fatal("零值配置应为关闭")
	}
	if (SSHFetchConfig{BaseURL: "ssh://git@x:22222"}).Configured() {
		t.Fatal("缺 KeyPath 应为关闭")
	}
	if (SSHFetchConfig{KeyPath: "~/.ssh/id"}).Configured() {
		t.Fatal("缺 BaseURL 应为关闭")
	}
	if !(SSHFetchConfig{BaseURL: "ssh://git@x:22222", KeyPath: "~/.ssh/id"}).Configured() {
		t.Fatal("双字段齐全应为开启")
	}
}

// TestFetchMRBySSH 基本 MR 拉取：Title/Author 来自 source 头 commit；TargetBranch 经
// HEAD 匹配推导为 main；SourceBranch 为 source 头短 sha；diff 文本含 README 前后内容
// 且统计不截断；本地路径 BaseURL 下 WebURL 为空（无 host 可提取）。
func TestFetchMRBySSH(t *testing.T) {
	f := newSSHGitFixture(t, 0)
	mr, diffs, err := FetchMRBySSH(context.Background(), localSSHCfg(f), "karl/litmus", 1)
	if err != nil {
		t.Fatalf("SSH 拉取 MR 不应报错: %v", err)
	}
	if mr.IID != 1 {
		t.Fatalf("IID = %d, 期望 1", mr.IID)
	}
	if mr.Title != "重构登录服务并修复并发计数" || mr.Author != "karl" {
		t.Fatalf("MR 元信息应来自 source 头 commit: %+v", mr)
	}
	if mr.TargetBranch != "main" {
		t.Fatalf("TargetBranch = %q, 期望 main（HEAD 匹配推导）", mr.TargetBranch)
	}
	if mr.SourceBranch != f.sourceFull[:8] {
		t.Fatalf("SourceBranch = %q, 期望 source 头短 sha %q", mr.SourceBranch, f.sourceFull[:8])
	}
	if mr.State != "" {
		t.Fatalf("State 应为空（SSH 无状态来源）: %q", mr.State)
	}
	if mr.WebURL != "" {
		t.Fatalf("本地路径 BaseURL 下 WebURL 应为空: %q", mr.WebURL)
	}
	if !strings.Contains(diffs.Text, "初始内容") || !strings.Contains(diffs.Text, "重构后的内容") {
		t.Fatalf("diff 文本应含 README 前后内容:\n%s", diffs.Text)
	}
	if diffs.Files != 1 {
		t.Fatalf("文件数 = %d, 期望 1", diffs.Files)
	}
	if diffs.Lines < 5 || diffs.Truncated {
		t.Fatalf("diff 统计异常: lines=%d truncated=%v", diffs.Lines, diffs.Truncated)
	}
}

// TestFetchMRBySSHLargeFileNotTruncated 大行数不再触发截断（分块全量审查仅单文件
// 字节/总量上限生效）：3500 行文件完整保留，Patches 单文件、Text 全量。
func TestFetchMRBySSHLargeFileNotTruncated(t *testing.T) {
	f := newSSHGitFixture(t, 3500)
	_, diffs, err := FetchMRBySSH(context.Background(), localSSHCfg(f), "karl/litmus", 1)
	if err != nil {
		t.Fatalf("大 diff 拉取不应报错: %v", err)
	}
	if diffs.Truncated {
		t.Fatal("仅超行数（字节未超限）不应置 truncated=true")
	}
	if diffs.Files != 2 || len(diffs.Patches) != 2 {
		t.Fatalf("文件数 = %d, patches = %d, 期望均 2（README + big.txt）", diffs.Files, len(diffs.Patches))
	}
	var big *FilePatch
	for i := range diffs.Patches {
		if diffs.Patches[i].Path == "big.txt" {
			big = &diffs.Patches[i]
			break
		}
	}
	if big == nil {
		t.Fatalf("Patches 应含 big.txt: %+v", diffs.Patches)
	}
	if got := strings.Count(big.Patch, "填充行"); got != 3500 {
		t.Fatalf("big.txt patch 应完整保留 3500 行, 实际 %d 行", got)
	}
	if !strings.Contains(diffs.Text, "填充行") || len(diffs.Text) < 30*1024 {
		t.Fatalf("Text 应为全量保留文本: %d 字节", len(diffs.Text))
	}
}

// TestFetchMRBySSHMergeRefMissing merge ref 缺失（仅 head ref 可拉）：报错文案明确
// 「merge ref 不可用且无法推导 target」。
func TestFetchMRBySSHMergeRefMissing(t *testing.T) {
	f := newSSHGitFixture(t, 0)
	_, _, err := FetchMRBySSH(context.Background(), localSSHCfg(f), "karl/litmus", 2)
	if err == nil {
		t.Fatal("merge ref 缺失应报错")
	}
	if !strings.Contains(err.Error(), "merge ref 不可用且无法推导 target") {
		t.Fatalf("报错应含「merge ref 不可用且无法推导 target」: %s", err.Error())
	}
}

// TestFetchMRBySSHRefsAbsent MR 不存在（merge/head ref 均无）：报错提及拉取失败。
func TestFetchMRBySSHRefsAbsent(t *testing.T) {
	f := newSSHGitFixture(t, 0)
	_, _, err := FetchMRBySSH(context.Background(), localSSHCfg(f), "karl/litmus", 99)
	if err == nil || !strings.Contains(err.Error(), "拉取 MR refs 失败") {
		t.Fatalf("MR 不存在应报拉取失败: %v", err)
	}
}

// TestFetchMRBySSHParentsInvalid merge ref 指向单 parent 提交（非 merge commit）：
// parents 解析失败报错。
func TestFetchMRBySSHParentsInvalid(t *testing.T) {
	f := newSSHGitFixture(t, 0)
	_, _, err := FetchMRBySSH(context.Background(), localSSHCfg(f), "karl/litmus", 3)
	if err == nil || !strings.Contains(err.Error(), "parents 解析失败") {
		t.Fatalf("单 parent 应报 parents 解析失败: %v", err)
	}
}

// TestFetchMRBySSHNotConfigured 通道未配置（缺字段）与入参非法：不触碰 git 直接报错。
func TestFetchMRBySSHNotConfigured(t *testing.T) {
	_, _, err := FetchMRBySSH(context.Background(), SSHFetchConfig{BaseURL: "ssh://git@x:22222"}, "karl/litmus", 1)
	if err == nil || !strings.Contains(err.Error(), "SSH 通道未配置") {
		t.Fatalf("缺 KeyPath 应明确报未配置: %v", err)
	}
	cfg := SSHFetchConfig{BaseURL: "ssh://git@x:22222", KeyPath: "/dev/null"}
	if _, _, err := FetchMRBySSH(context.Background(), cfg, "", 1); err == nil || !strings.Contains(err.Error(), "参数非法") {
		t.Fatalf("空项目路径应报参数非法: %v", err)
	}
	if _, _, err := FetchMRBySSH(context.Background(), cfg, "karl/litmus", 0); err == nil || !strings.Contains(err.Error(), "参数非法") {
		t.Fatalf("IID 0 应报参数非法: %v", err)
	}
}

// TestFetchMRBySSHCtxCancel ctx 已取消：命令不执行，错误链含 context.Canceled
//（同 REST 通道 TestClientCtxCancelAndResponseLimit 的取消透传语义）。
func TestFetchMRBySSHCtxCancel(t *testing.T) {
	f := newSSHGitFixture(t, 0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := FetchMRBySSH(ctx, localSSHCfg(f), "karl/litmus", 1)
	if err == nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("ctx 取消应报错且错误链含 context.Canceled: %v", err)
	}
}

// TestSSHWebURL 展示用 WebURL 拼装：ssh BaseURL 提取 host（去端口与用户）；本地路径
// 无 host 返回空串。
func TestSSHWebURL(t *testing.T) {
	if got := sshWebURL("ssh://git@gitlab.example.com:22222", "karl/litmus", 51); got != "https://gitlab.example.com/karl/litmus/-/merge_requests/51" {
		t.Fatalf("ssh 形态 WebURL = %q", got)
	}
	if got := sshWebURL("/tmp/gitlab-root", "karl/litmus", 51); got != "" {
		t.Fatalf("本地路径 WebURL 应为空: %q", got)
	}
}

// TestExpandHome 私钥路径 ~ 前缀展开（~ 与 ~/x → 主目录；绝对路径原样）。
func TestExpandHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if got := expandHome("~/deploy/id_ed25519"); got != filepath.Join(home, "deploy", "id_ed25519") {
		t.Fatalf("~/ 路径展开异常: %q", got)
	}
	if got := expandHome("~"); got != home {
		t.Fatalf("~ 展开异常: %q", got)
	}
	if got := expandHome("/abs/path/key"); got != "/abs/path/key" {
		t.Fatalf("绝对路径不应展开: %q", got)
	}
}

// —— 分支输入形态（分支 vs 默认分支，merge-base 定界）——

// newSSHBranchFixture 构造分支形态的本地 bare 仓库：main 默认分支在分叉后继续前进
//（新增 main-only.txt——验证 merge-base 定界不受默认分支前进影响），目标分支直接用
// 多级名 version/1.2.0（覆盖多级分支名的 fetch refspec），含两个提交（改写 README +
// 新增 feature.txt），中间锚定基线分支 version/1.1.8（版本线仓库场景：1.2.0 基于
// 1.1.8 继续开发）；另推一个孤儿分支 orphan（无共同祖先——merge-base 无交点用例）。
func newSSHBranchFixture(t *testing.T) *sshGitFixture {
	t.Helper()
	root := t.TempDir()
	bare := filepath.Join(root, "karl", "litmus.git")
	if err := os.MkdirAll(filepath.Dir(bare), 0o755); err != nil {
		t.Fatalf("建 bare 父目录失败: %v", err)
	}
	gitRun(t, "", "init", "--bare", bare)
	// bare HEAD 指向 main：对齐 GitLab 默认分支语义（ls-remote HEAD 返回 main+sha）
	gitRun(t, bare, "symbolic-ref", "HEAD", "refs/heads/main")

	work := t.TempDir()
	gitRun(t, work, "init")
	gitRun(t, work, "symbolic-ref", "HEAD", "refs/heads/main")
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(work, name), []byte(content), 0o644); err != nil {
			t.Fatalf("写 %s 失败: %v", name, err)
		}
	}
	// main 初始提交（分叉点）→ 多级分支 version/1.2.0 两个提交（中间锚 version/1.1.8
	// 基线）→ 回 main 追加前进提交
	write("README.md", "初始内容\n")
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "初始提交")
	gitRun(t, work, "checkout", "-b", "version/1.2.0")
	write("README.md", "分支重构后的内容\n")
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "重构登录服务并修复并发计数")
	// 版本线基线分支：version/1.1.8 锚在首个重构提交（1.2.0 后续提交相对它为增量）
	gitRun(t, work, "branch", "version/1.1.8")
	write("feature.txt", "分支新文件内容\n")
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "新增分支特性文件")
	gitRun(t, work, "checkout", "main")
	write("main-only.txt", "默认分支后续前进的改动\n")
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "main 前进提交")
	// 孤儿分支（无共同祖先）：merge-base 无交点用例
	gitRun(t, work, "checkout", "--orphan", "orphan")
	gitRun(t, work, "commit", "--allow-empty", "-m", "孤儿分支提交")
	gitRun(t, work, "push", bare, "main", "version/1.1.8", "version/1.2.0", "orphan")
	return &sshGitFixture{root: root, bare: bare, work: work}
}

// TestFetchBranchBySSH 基本 分支拉取：IID=0（分支标记）；Title/Author 来自分支头
// commit；TargetBranch=默认分支名 main（ls-remote 推导）；SourceBranch=分支名（分支模式
// 有准确名，不用短 sha 兜底）；diff 含分支两侧改动（README+feature.txt）且不混入 main
// 前进提交（merge-base 定界正确）；本地路径 BaseURL 下 WebURL 为空。
func TestFetchBranchBySSH(t *testing.T) {
	f := newSSHBranchFixture(t)
	mr, diffs, err := FetchBranchBySSH(context.Background(), localSSHCfg(f), "karl/litmus", "version/1.2.0", "")
	if err != nil {
		t.Fatalf("SSH 拉取分支不应报错: %v", err)
	}
	if mr.IID != 0 {
		t.Fatalf("分支模式 IID = %d, 期望 0（分支标记）", mr.IID)
	}
	if mr.Title != "新增分支特性文件" || mr.Author != "karl" {
		t.Fatalf("分支元信息应来自分支头 commit: %+v", mr)
	}
	if mr.TargetBranch != "main" {
		t.Fatalf("TargetBranch = %q, 期望 main（默认分支）", mr.TargetBranch)
	}
	if mr.SourceBranch != "version/1.2.0" {
		t.Fatalf("SourceBranch = %q, 期望分支名 version/1.2.0", mr.SourceBranch)
	}
	if mr.State != "" {
		t.Fatalf("State 应为空（分支模式无状态来源）: %q", mr.State)
	}
	if mr.WebURL != "" {
		t.Fatalf("本地路径 BaseURL 下 WebURL 应为空: %q", mr.WebURL)
	}
	if !strings.Contains(diffs.Text, "初始内容") || !strings.Contains(diffs.Text, "分支重构后的内容") ||
		!strings.Contains(diffs.Text, "分支新文件内容") {
		t.Fatalf("diff 文本应含分支两侧改动:\n%s", diffs.Text)
	}
	if strings.Contains(diffs.Text, "main-only.txt") || strings.Contains(diffs.Text, "默认分支后续前进的改动") {
		t.Fatalf("merge-base 定界失效：diff 混入了默认分支前进提交:\n%s", diffs.Text)
	}
	if diffs.Files != 2 {
		t.Fatalf("文件数 = %d, 期望 2（README + feature.txt）", diffs.Files)
	}
	paths := map[string]bool{}
	for _, fp := range diffs.Patches {
		paths[fp.Path] = true
	}
	if len(diffs.Patches) != 2 || !paths["README.md"] || !paths["feature.txt"] {
		t.Fatalf("按文件切分异常（路径解析覆盖 README/feature）: %+v", diffs.Patches)
	}
	if diffs.Lines < 5 || diffs.Truncated {
		t.Fatalf("diff 统计异常: lines=%d truncated=%v", diffs.Lines, diffs.Truncated)
	}

	// 同一分支与默认分支重合（diff 为空但可完成）：main vs main → merge-base=main 头
	mr2, diffs2, err := FetchBranchBySSH(context.Background(), localSSHCfg(f), "karl/litmus", "main", "")
	if err != nil {
		t.Fatalf("分支=默认分支不应报错: %v", err)
	}
	if mr2.SourceBranch != "main" || mr2.TargetBranch != "main" || diffs2.Files != 0 || diffs2.Text != "" {
		t.Fatalf("分支=默认分支应得空 diff: %+v %+v", mr2, diffs2)
	}
}

// TestFetchBranchBySSHExplicitBase 显式指定基线分支（版本线仓库场景）：
// version/1.2.0 基线指定 version/1.1.8 → TargetBranch=version/1.1.8（不走默认分支
// 推导）；diff 只含相对 1.1.8 的增量（feature.txt），不含 1.1.8 已含的 README 重构；
// 基线分支不存在时 fetch 报「不存在或 SSH 无访问权限」。
func TestFetchBranchBySSHExplicitBase(t *testing.T) {
	f := newSSHBranchFixture(t)
	mr, diffs, err := FetchBranchBySSH(context.Background(), localSSHCfg(f), "karl/litmus", "version/1.2.0", "version/1.1.8")
	if err != nil {
		t.Fatalf("指定基线分支不应报错: %v", err)
	}
	if mr.TargetBranch != "version/1.1.8" {
		t.Fatalf("TargetBranch = %q, 期望 version/1.1.8（显式基线）", mr.TargetBranch)
	}
	if mr.SourceBranch != "version/1.2.0" {
		t.Fatalf("SourceBranch = %q, 期望 version/1.2.0", mr.SourceBranch)
	}
	if !strings.Contains(diffs.Text, "分支新文件内容") {
		t.Fatalf("diff 应含基线后的增量（feature.txt）:\n%s", diffs.Text)
	}
	if strings.Contains(diffs.Text, "分支重构后的内容") {
		t.Fatalf("diff 不应混入基线分支已含的 README 重构:\n%s", diffs.Text)
	}
	if diffs.Files != 1 {
		t.Fatalf("文件数 = %d, 期望 1（仅 feature.txt）", diffs.Files)
	}

	// 基线分支不存在：与目标分支同级别的「不存在或无权限」报错
	_, _, err = FetchBranchBySSH(context.Background(), localSSHCfg(f), "karl/litmus", "version/1.2.0", "no-such-base")
	if err == nil || !strings.Contains(err.Error(), "不存在或 SSH 无访问权限") {
		t.Fatalf("基线分支不存在应报「不存在或无权限」: %v", err)
	}
}

// TestFetchBranchBySSHBranchAbsent 分支不存在：报错文案含「不存在或 SSH 无访问权限」。
func TestFetchBranchBySSHBranchAbsent(t *testing.T) {
	f := newSSHBranchFixture(t)
	_, _, err := FetchBranchBySSH(context.Background(), localSSHCfg(f), "karl/litmus", "no-such-branch", "")
	if err == nil || !strings.Contains(err.Error(), "不存在或 SSH 无访问权限") {
		t.Fatalf("分支不存在应报「不存在或无权限」: %v", err)
	}
}

// TestFetchBranchBySSHNoCommonAncestor 孤儿分支（无共同祖先）：merge-base 无输出 →
// 报错文案含「无交点」与拆小范围提示（浅历史定界失败路径）。
func TestFetchBranchBySSHNoCommonAncestor(t *testing.T) {
	f := newSSHBranchFixture(t)
	_, _, err := FetchBranchBySSH(context.Background(), localSSHCfg(f), "karl/litmus", "orphan", "")
	if err == nil || !strings.Contains(err.Error(), "无交点") || !strings.Contains(err.Error(), "指定基线分支") {
		t.Fatalf("无共同祖先应报浅层无交点: %v", err)
	}
}

// TestFetchBranchBySSHNotConfigured 分支通道未配置（缺字段）与入参非法：不触碰 git
// 直接报错（同 FetchMRBySSH 模式）。
func TestFetchBranchBySSHNotConfigured(t *testing.T) {
	_, _, err := FetchBranchBySSH(context.Background(), SSHFetchConfig{BaseURL: "ssh://git@x:22222"}, "karl/litmus", "main", "")
	if err == nil || !strings.Contains(err.Error(), "SSH 通道未配置") {
		t.Fatalf("缺 KeyPath 应明确报未配置: %v", err)
	}
	cfg := SSHFetchConfig{BaseURL: "ssh://git@x:22222", KeyPath: "/dev/null"}
	if _, _, err := FetchBranchBySSH(context.Background(), cfg, "", "main", ""); err == nil || !strings.Contains(err.Error(), "参数非法") {
		t.Fatalf("空项目路径应报参数非法: %v", err)
	}
	if _, _, err := FetchBranchBySSH(context.Background(), cfg, "karl/litmus", "", "main"); err == nil || !strings.Contains(err.Error(), "参数非法") {
		t.Fatalf("空分支名应报参数非法: %v", err)
	}
}

// TestSSHBranchWebURL 分支形态展示地址拼装：ssh BaseURL 提取 host（去端口与用户）；
// 本地路径无 host 返回空串；分支名含 / 原样拼接。
func TestSSHBranchWebURL(t *testing.T) {
	if got := sshBranchWebURL("ssh://git@gitlab.example.com:22222", "karl/litmus", "version/1.2.0"); got != "https://gitlab.example.com/karl/litmus/-/tree/version/1.2.0" {
		t.Fatalf("ssh 形态分支 WebURL = %q", got)
	}
	if got := sshBranchWebURL("/tmp/gitlab-root", "karl/litmus", "main"); got != "" {
		t.Fatalf("本地路径分支 WebURL 应为空: %q", got)
	}
}
