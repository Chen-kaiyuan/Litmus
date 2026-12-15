// AI 代码分析域（M7）：发起 GitLab MR 分析（异步执行）→ 结构化 findings 落库 → 自包含
// HTML 报告。设计语义见 docs（M7 方案）：
//
// 输入解析（CreateAnalysis）：
//   - 完整 MR URL（https://host/group/proj/-/merge_requests/123）→ 解析出项目路径 + IID，
//     异步执行时按路径 GetProjectByPath 定位 GitLab 仓库（URL 可指向任意仓库，不依赖
//     项目绑定的映射）
//   - 完整分支 URL（https://host/group/proj/-/tree/<branch> 或 /-/commits/<branch>；
//     分支名可含 /（如 version/1.2.0），为分隔符后的路径剩余全部；?query/#hash 忽略）
//     → 解析出项目路径 + 分支名，分析语义 = 分支 vs 仓库默认分支的变更（从 merge-base
//     起算，不受默认分支后续前进影响——定界思想同 gitlab-mr-review 技能）；记录 Branch
//     列、mr_iid=0（分支形态标记）
//   - 纯数字（MR IID）→ 用当前 litmus 项目绑定的 gitlab_project_id（PATCH projects 配置）
//
// 状态机（异步 goroutine 执行，前端轮询）：
//
//	pending（发起，建记录即返回）→ running（拉 MR/diff 中）→ done（findings 落库）/
//	failed（error 落列，截断 2048；含 panic 恢复）——避免大 MR 分析挂死 HTTP。
//
// 权限（身份权限制，scope 走 ResCodes，见 authz.go）：
//   - 读（列表/详情/报告）：所有登录用户（身份门 codes:read 收窄）
//   - 发起/重新分析（写）：身份门 codes:write
//   - 删除：身份门 codes:delete
//
// 降级守卫：AI Provider 未配置，或 GitLab 数据源（REST 客户端与 SSH 通道）均未配置 →
// 发起即 400 明确提示（分析必然失败，不建 pending 记录）；SSH 通道已配置时允许发起
// （完整 URL 走 SSH 拉取）；异步执行中 REST 配置被清空 → 记录置 failed（同缺陷分析语义）。
//
// MR 数据源通道选择（SSH 通道，M7 补充）：默认走 GitLab REST API；config.yaml gitlab 段
// 的 ssh_base_url+ssh_key_path 配置完整且分析以完整 MR/分支 URL 发起时，runAnalysis 改走
// SSH 通道（git 协议拉 merge ref / 双分支，见 internal/gitlab/ssh.go——适用于服务器到
// GitLab HTTPS 不通但 SSH 可达的环境，deploy key 只读授权）。SSH 通道无数字项目 ID（记录
// 的 gitlab_project_id 不回填，列展示无碍）；纯 IID 输入与重新分析无路径可用，仍需 REST
// API（SSH 模式下置 failed 提示改用完整 URL）。分支输入形态两通道均支持：SSH 走
// FetchBranchBySSH（merge-base 定界）；HTTPS 走 default_branch+compare API+分支头提交
// 元信息（REST compare 为两点 diff，默认分支已前进场景与 SSH 通道的三点定界存在已知
// 偏差）。
//
// 维度快照：发起时按字典解析 {key,label,value} 落库，字典后续改动/删除不影响历史报告
// （analysis_dimensions 不建外键）；重新分析 = 复制原记录参数建新 pending 记录（历史保留）。
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/ai/prompts"
	"github.com/Chen-kaiyuan/Litmus/internal/gitlab"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 分析状态取值（与 OpenAPI CodeAnalysisStatus 枚举一致）。
const (
	AnalysisStatusPending = "pending"
	AnalysisStatusRunning = "running"
	AnalysisStatusDone    = "done"
	AnalysisStatusFailed  = "failed"
)

// 代码分析域限制。
const (
	// maxAnalysisDimensions 单次分析的维度个数上限
	maxAnalysisDimensions = 16
	// maxAnalysisMRRefLen mr_ref 输入长度上限（字符）
	maxAnalysisMRRefLen = 2048
	// maxAnalysisBranchLen 分支名（含基线分支）长度上限（字符）
	maxAnalysisBranchLen = 256
)

// validAnalysisStatuses 状态枚举（列表筛选用）。
var validAnalysisStatuses = map[string]struct{}{
	AnalysisStatusPending: {}, AnalysisStatusRunning: {},
	AnalysisStatusDone: {}, AnalysisStatusFailed: {},
}

// CodeAnalysisService 代码分析服务。ai 为 AI 集成运行时容器、gitlab 为出向客户端容器
// （均由 settings 保存后热替换，每次使用时取当前值，见 service/holder.go）；nil 容器
// 按“未配置”处理（发起 400 明确提示）。sshCfg 为代码分析 SSH 数据源通道配置（main 启动
// 时从 config.yaml gitlab 段注入，零值=通道关闭；静态配置，不随 settings 热替换）。
type CodeAnalysisService struct {
	db     *gorm.DB
	ai     *Holder[AIRuntime]
	gitlab *Holder[*gitlab.Client]
	sshCfg gitlab.SSHFetchConfig
}

// NewCodeAnalysisService 构造代码分析服务（main 经 integrationHolders 装配，测试注入
// Mock 运行时与假 GitLab 客户端）。
func NewCodeAnalysisService(db *gorm.DB, ai *Holder[AIRuntime], gitlab *Holder[*gitlab.Client]) *CodeAnalysisService {
	return &CodeAnalysisService{db: db, ai: ai, gitlab: gitlab}
}

// SetSSHFetchConfig 注入 SSH 数据源通道配置（main 启动装配；config.yaml gitlab 段的
// ssh_base_url+ssh_key_path，改动需重启生效）。
func (s *CodeAnalysisService) SetSSHFetchConfig(cfg gitlab.SSHFetchConfig) {
	s.sshCfg = cfg
}

// aiRuntime 取当前 AI 运行时（未挂载容器返回零值 = 未配置）。
func (s *CodeAnalysisService) aiRuntime() AIRuntime {
	if s.ai == nil {
		return AIRuntime{}
	}
	return s.ai.Get()
}

// gitlabClient 取当前出向客户端（未配置/未挂载返回 nil）。
func (s *CodeAnalysisService) gitlabClient() *gitlab.Client {
	if s.gitlab == nil {
		return nil
	}
	return s.gitlab.Get()
}

// DimensionChoice 发起分析时的维度选择（key 命中字典；value 为枚举值，可空=只圈维度）。
type DimensionChoice struct {
	Key   string
	Value string
}

// CodeAnalysisInput 发起分析入参：MRRef 为完整 MR URL、完整分支 URL（/-/tree/ 或
// /-/commits/ 形态）或纯 MR IID（十进制数字）。BaseBranch 为分支形态的可选对比基线
// 分支（空=仓库默认分支；版本线仓库与默认分支无共同历史时指定如 version/1.1.8），
// 仅分支 URL 输入时生效（MR/纯 IID 输入忽略并校验拒绝——避免静默丢弃）。
type CodeAnalysisInput struct {
	MRRef      string
	BaseBranch string
	Dimensions []DimensionChoice
}

// CodeAnalysisListQuery 列表过滤与分页（keyword 匹配 MR 标题；dimension 按维度 key 命中
// 快照，LIKE 匹配 JSON 文本——key 格式受限故无通配注入风险）。
type CodeAnalysisListQuery struct {
	Status    string
	Keyword   string
	Dimension string
	Limit     int
	Offset    int
}

// CreateAnalysis 发起分析（写=codes:write 身份门，见文件头权限语义）：
// 解析输入（URL→path+IID/分支名；纯 IID→项目绑定映射）→ 校验维度命中字典 → 建 pending
// 记录并返回 → goroutine 异步执行（runAnalysis）。Provider/GitLab 未配置 400（不建记录）；
// 项目无 GitLab 映射（IID 输入时）400。
func (s *CodeAnalysisService) CreateAnalysis(id *Identity, projectID int64, in CodeAnalysisInput) (*store.CodeAnalysis, error) {
	if err := authorizeProjectResource(s.db, id, projectID, ResCodes, ScopeWrite); err != nil {
		return nil, err
	}
	// 降级守卫：任一数据源未配置时分析必然失败，提前 400（不建 pending 记录）；
	// SSH 通道已配置时允许发起（完整 URL 输入走 SSH 拉取，无需 REST 客户端）
	if s.aiRuntime().Provider == nil {
		return nil, fmt.Errorf("%w: AI Provider 未配置，无法发起代码分析（系统设置-系统集成 配置后启用）", ErrInvalidArgument)
	}
	if s.gitlabClient() == nil && !s.sshCfg.Configured() {
		return nil, fmt.Errorf("%w: GitLab 出向未配置，无法拉取 MR（系统设置-系统集成 配置后启用；或在 config.yaml 配置 gitlab.ssh_base_url/ssh_key_path 走 SSH 通道）", ErrInvalidArgument)
	}
	path, iid, branch, projectRef, err := s.resolveMRRef(projectID, in.MRRef)
	if err != nil {
		return nil, err
	}
	// 基线分支：仅分支形态生效；MR/纯 IID 输入时传值 400（避免静默丢弃）
	baseBranch := strings.TrimSpace(in.BaseBranch)
	if len(baseBranch) > maxAnalysisBranchLen {
		return nil, fmt.Errorf("%w: base_branch 超长（≤%d 字符）", ErrInvalidArgument, maxAnalysisBranchLen)
	}
	if baseBranch != "" {
		if branch == "" {
			return nil, fmt.Errorf("%w: base_branch 仅支持分支 URL 输入（MR 地址分析对比的是 MR 的目标分支）", ErrInvalidArgument)
		}
		if strings.ContainsAny(baseBranch, " \t\r\n\x00") || strings.Contains(baseBranch, "..") || strings.HasPrefix(baseBranch, "-") || strings.HasPrefix(baseBranch, "/") || strings.HasSuffix(baseBranch, "/") || strings.Contains(baseBranch, "//") || baseBranch == "." || baseBranch == "HEAD" {
			return nil, fmt.Errorf("%w: base_branch %q 含非法字符或形态（分支名不得含空白/..、不得以 - 或 / 开头）", ErrInvalidArgument, baseBranch)
		}
	}
	dims, err := s.resolveDimensions(id, in.Dimensions)
	if err != nil {
		return nil, err
	}
	analysis := &store.CodeAnalysis{
		ProjectID: projectID, GitlabProjectID: projectRef, GitlabPath: path,
		GitlabMRIID: iid,
		Branch:      branch, BaseBranch: baseBranch,
		Dimensions: dims, Status: AnalysisStatusPending, CreatedBy: id.UserID,
	}
	if err := s.db.Create(analysis).Error; err != nil {
		return nil, fmt.Errorf("创建分析记录: %w", err)
	}
	// 异步执行（独立超时 ctx，不用请求 ctx——请求返回后 ctx 即取消）；
	// panic 由 runAnalysis 顶层 recover 捕获置 failed
	go s.runAnalysis(analysis.ID, analysis.GitlabProjectID, path)
	return analysis, nil
}

// ListCodeAnalyses 项目内分析分页列表（按创建倒序，id DESC）+ 过滤（status/keyword/
// dimension）+ total。读=所有登录用户。
func (s *CodeAnalysisService) ListCodeAnalyses(id *Identity, projectID int64, q CodeAnalysisListQuery) ([]store.CodeAnalysis, int64, error) {
	if err := authorizeProjectResource(s.db, id, projectID, ResCodes, ScopeRead); err != nil {
		return nil, 0, err
	}
	base := s.db.Model(&store.CodeAnalysis{}).Where("project_id = ?", projectID)
	if q.Status != "" {
		if _, ok := validAnalysisStatuses[q.Status]; !ok {
			return nil, 0, fmt.Errorf("%w: 状态 %q 非法（pending/running/done/failed）", ErrInvalidArgument, q.Status)
		}
		base = base.Where("status = ?", q.Status)
	}
	if q.Keyword != "" {
		base = base.Where("mr_title LIKE ? ESCAPE '\\'", likePattern(q.Keyword))
	}
	if q.Dimension != "" {
		// 快照 JSON 文本命中（key 格式受限 ^[a-z][a-z0-9_]{0,31}$，无 LIKE 通配字符）
		base = base.Where("dimensions LIKE ?", `%"key":"`+q.Dimension+`"%`)
	}
	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("统计分析数: %w", err)
	}
	if q.Limit <= 0 {
		q.Limit = 20
	}
	if q.Limit > 100 {
		q.Limit = 100
	}
	if q.Offset < 0 {
		q.Offset = 0
	}
	var items []store.CodeAnalysis
	if err := base.Order("id DESC").Limit(q.Limit).Offset(q.Offset).Find(&items).Error; err != nil {
		return nil, 0, fmt.Errorf("查询分析列表: %w", err)
	}
	return items, total, nil
}

// GetCodeAnalysis 分析详情（读=所有登录用户；不存在/路径项目与记录不一致 404）。
func (s *CodeAnalysisService) GetCodeAnalysis(id *Identity, projectID, analysisID int64) (*store.CodeAnalysis, error) {
	analysis, err := s.loadForAuth(id, projectID, analysisID, ScopeRead)
	if err != nil {
		return nil, err
	}
	return analysis, nil
}

// DeleteCodeAnalysis 删除分析记录（codes:delete 身份门；不存在/路径不一致 404）。
func (s *CodeAnalysisService) DeleteCodeAnalysis(id *Identity, projectID, analysisID int64) error {
	analysis, err := s.loadForAuth(id, projectID, analysisID, ScopeDelete)
	if err != nil {
		return err
	}
	res := s.db.Delete(&store.CodeAnalysis{}, analysis.ID)
	if res.Error != nil {
		return fmt.Errorf("删除分析记录: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// ReanalyzeCodeAnalysis 重新分析（写=codes:write 身份门）：复制原记录的 GitLab 仓库
// 映射/项目路径/MR 编号/分支名/基线分支/维度快照建新 pending 记录（历史保留，MR/分支迭代
// 后可对比报告版本），异步重拉全量元信息与 diff。数据源路由与发起时一致：有数字项目 ID
// 走 REST；无 ID 但有路径存档（SSH 通道发起的记录）→ SSH 配置时直接拉取、REST 配置时按
// 路径重新定位（发起时定位即失败的记录也因此可重试）。两者皆无或既非 MR 也非分支形态 →
// 400 提示用完整 URL 重新发起。
func (s *CodeAnalysisService) ReanalyzeCodeAnalysis(id *Identity, projectID, analysisID int64) (*store.CodeAnalysis, error) {
	origin, err := s.loadForAuth(id, projectID, analysisID, ScopeWrite)
	if err != nil {
		return nil, err
	}
	if s.aiRuntime().Provider == nil {
		return nil, fmt.Errorf("%w: AI Provider 未配置，无法发起代码分析（系统设置-系统集成 配置后启用）", ErrInvalidArgument)
	}
	// MR 形态需 iid、分支形态需 branch（iid=0）；两者皆缺（不应出现，防御）400。
	if origin.GitlabMRIID <= 0 && origin.Branch == "" {
		return nil, fmt.Errorf("%w: 原记录既非 MR 也非分支形态，无法重新分析", ErrInvalidArgument)
	}
	// 无数字项目 ID 且无路径存档（纯 IID 但项目映射被解绑等）→ 无从重拉，提示重新发起
	// ——此判定先于出向配置守卫（SSH 发起的记录在 REST 未配置时首要提示是重新发起而非
	// 配置出向）。
	if origin.GitlabProjectID == nil && origin.GitlabPath == "" {
		return nil, fmt.Errorf("%w: 原分析未解析出 GitLab 仓库且无路径存档，无法重新分析（请用完整 MR/分支 URL 重新发起）", ErrInvalidArgument)
	}
	if s.gitlabClient() == nil && !s.sshCfg.Configured() {
		return nil, fmt.Errorf("%w: GitLab 出向未配置，无法拉取 MR（系统设置-系统集成 配置后启用；或在 config.yaml 配置 gitlab.ssh_base_url/ssh_key_path 走 SSH 通道）", ErrInvalidArgument)
	}
	analysis := &store.CodeAnalysis{
		ProjectID: origin.ProjectID, GitlabProjectID: origin.GitlabProjectID,
		GitlabPath: origin.GitlabPath,
		GitlabMRIID: origin.GitlabMRIID, Branch: origin.Branch, BaseBranch: origin.BaseBranch,
		Dimensions: origin.Dimensions,
		Status: AnalysisStatusPending, CreatedBy: id.UserID,
	}
	if err := s.db.Create(analysis).Error; err != nil {
		return nil, fmt.Errorf("创建重新分析记录: %w", err)
	}
	go s.runAnalysis(analysis.ID, analysis.GitlabProjectID, origin.GitlabPath)
	return analysis, nil
}

// resolveMRRef 解析 MR/分支引用输入（三种形态，见文件头）：
//   - 纯数字 → path=""（无路径），返回项目绑定的 gitlab_project_id（未映射 400）
//   - 完整 MR URL → path=group/proj（已去 host），projectRef=nil（异步按路径解析）
//   - 完整分支 URL（/-/tree/ 或 /-/commits/）→ path=group/proj + 分支名（分隔符后的
//     路径剩余全部，可含 /），iid=0、branch 形态（异步按分支 vs 默认分支分析）
func (s *CodeAnalysisService) resolveMRRef(projectID int64, ref string) (path string, iid int64, branch string, projectRef *int64, err error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || len([]rune(ref)) > maxAnalysisMRRefLen {
		return "", 0, "", nil, fmt.Errorf("%w: mr_ref 非法（MR URL、分支 URL 或纯 IID，≤%d 字符）", ErrInvalidArgument, maxAnalysisMRRefLen)
	}
	// 纯数字 → IID 模式：用项目绑定的 GitLab 仓库
	if n, perr := strconv.ParseInt(ref, 10, 64); perr == nil {
		if n <= 0 {
			return "", 0, "", nil, fmt.Errorf("%w: MR IID 必须为正整数", ErrInvalidArgument)
		}
		var project store.Project
		if derr := s.db.Select("id", "gitlab_project_id").First(&project, projectID).Error; derr != nil {
			if errors.Is(derr, gorm.ErrRecordNotFound) {
				return "", 0, "", nil, ErrNotFound
			}
			return "", 0, "", nil, fmt.Errorf("查询项目: %w", derr)
		}
		if project.GitlabProjectID == nil || *project.GitlabProjectID <= 0 {
			return "", 0, "", nil, fmt.Errorf("%w: 项目未配置 GitLab 仓库映射（mr_ref 传纯 IID 需项目已绑定 gitlab_project_id，或改用完整 MR URL）", ErrInvalidArgument)
		}
		return "", n, "", project.GitlabProjectID, nil
	}
	// 完整 URL → 提取项目路径 + IID / 分支名
	u := ref
	for _, prefix := range []string{"https://", "http://"} {
		u = strings.TrimPrefix(u, prefix)
	}
	const sep = "/-/merge_requests/"
	idx := strings.Index(u, sep)
	if idx <= 0 {
		// 非 MR URL：尝试分支 URL（/-/tree/<branch> 与 /-/commits/<branch> 形态）
		if bpath, bname, berr := parseBranchURL(u); berr == nil {
			return bpath, 0, bname, nil, nil
		}
		return "", 0, "", nil, fmt.Errorf("%w: mr_ref 不是合法的 MR/分支 URL（形如 https://gitlab.example.com/group/proj/-/merge_requests/123 或 .../-/tree/version/1.2.0）", ErrInvalidArgument)
	}
	// host/group/proj → 去 host 段取项目路径（URL 模式必含 host，首段之后才是仓库路径）
	full := u[:idx]
	slash := strings.Index(full, "/")
	if slash <= 0 || slash == len(full)-1 {
		return "", 0, "", nil, fmt.Errorf("%w: mr_ref 缺少项目路径段（group/proj）", ErrInvalidArgument)
	}
	path = full[slash+1:]
	// IID：分隔符后的前导数字（容忍尾随 /diffs 等路径段与 query/hash）
	rest := u[idx+len(sep):]
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 {
		return "", 0, "", nil, fmt.Errorf("%w: mr_ref 中未找到 MR IID", ErrInvalidArgument)
	}
	iid, perr := strconv.ParseInt(rest[:end], 10, 64)
	if perr != nil || iid <= 0 {
		return "", 0, "", nil, fmt.Errorf("%w: mr_ref 中 MR IID 非法（正整数）", ErrInvalidArgument)
	}
	return path, iid, "", nil, nil
}

// parseBranchURL 解析分支 URL（/-/tree/<branch> 或 /-/commits/<branch>）：
// 返回项目路径与分支名；分支名为分隔符后的路径剩余全部（可含 /，如 version/1.2.0），
// 剥 ?query/#hash 与尾随斜杠；分支名空（仅空白）报错。
func parseBranchURL(u string) (path, branch string, err error) {
	for _, sep := range []string{"/-/tree/", "/-/commits/"} {
		idx := strings.Index(u, sep)
		if idx <= 0 {
			continue
		}
		full := u[:idx]
		slash := strings.Index(full, "/")
		if slash <= 0 || slash == len(full)-1 {
			return "", "", fmt.Errorf("缺少项目路径段（group/proj）")
		}
		rest := u[idx+len(sep):]
		if i := strings.IndexAny(rest, "?#"); i >= 0 {
			rest = rest[:i]
		}
		rest = strings.TrimSpace(strings.TrimRight(rest, "/"))
		if rest == "" {
			return "", "", fmt.Errorf("未找到分支名")
		}
		return full[slash+1:], rest, nil
	}
	return "", "", fmt.Errorf("不是分支 URL")
}

// branchWebURL 拼分支展示地址（HTTPS 分支通道的 WebURL 无 REST 来源字段，用仓库根
// 地址拼 tree 页）：https://<base>/<path>/-/tree/<branch>。
func branchWebURL(baseURL, projectPath, branch string) string {
	return strings.TrimSuffix(baseURL, "/") + "/" + strings.TrimPrefix(projectPath, "/") +
		"/-/tree/" + branch
}

// resolveDimensions 解析维度选择 → 发起时刻快照（key 必须命中字典；value 非空时须命中
// 该维度枚举；同 key 重复 400；个数上限 16）。发起人身份任意（维度字典全员可读）。
func (s *CodeAnalysisService) resolveDimensions(id *Identity, choices []DimensionChoice) (store.DimensionList, error) {
	if len(choices) > maxAnalysisDimensions {
		return nil, fmt.Errorf("%w: 维度不能超过 %d 个", ErrInvalidArgument, maxAnalysisDimensions)
	}
	if len(choices) == 0 {
		return store.DimensionList{}, nil
	}
	_ = id // 发起人仅用于后续审计（Audit 中间件），此处不校验身份
	seen := make(map[string]struct{}, len(choices))
	out := make(store.DimensionList, 0, len(choices))
	for _, c := range choices {
		if !analysisDimKeyRe.MatchString(c.Key) {
			return nil, fmt.Errorf("%w: 维度 key %q 非法（小写字母开头，字母/数字/下划线，≤32 字符）", ErrInvalidArgument, c.Key)
		}
		if _, dup := seen[c.Key]; dup {
			return nil, fmt.Errorf("%w: 维度 %q 重复", ErrInvalidArgument, c.Key)
		}
		seen[c.Key] = struct{}{}
		var dim store.AnalysisDimension
		if err := s.db.Where("key = ?", c.Key).First(&dim).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, fmt.Errorf("%w: 维度 %q 不在字典内", ErrInvalidArgument, c.Key)
			}
			return nil, fmt.Errorf("查询维度字典: %w", err)
		}
		if c.Value != "" {
			found := false
			for _, o := range dim.Options {
				if o.Value == c.Value {
					found = true
					break
				}
			}
			if !found {
				return nil, fmt.Errorf("%w: 维度 %q 的取值 %q 不在枚举内", ErrInvalidArgument, c.Key, c.Value)
			}
		}
		out = append(out, store.DimensionSnapshot{Key: dim.Key, Label: dim.Label, Value: c.Value})
	}
	return out, nil
}

// runAnalysis 异步执行分析（CreateAnalysis/ReanalyzeCodeAnalysis 的 goroutine 体）：
// pending → running →（拉 MR/分支元信息与 diffs 回填）→（AI 审查）→ done；任一步失败
// 置 failed（error 截断 2048）；顶层 recover 捕获 panic 同样置 failed。
// gitlabProjectID 为 nil 时按 path 解析（URL 发起）；path 为空串表示 projectID 已知。
// MR 数据源通道选择（见文件头）：SSH 通道已配置且带项目路径（完整 URL 发起）→ 走
// SSH 拉取（免 REST API，无数字项目 ID）；否则走 REST API（原路径不变）。分支形态
// （analysis.Branch 非空，mr_iid=0）在两通道内分别接线：SSH 走 FetchBranchBySSH
// （merge-base 定界）；HTTPS 走 default_branch+compare+分支头提交元信息。
func (s *CodeAnalysisService) runAnalysis(analysisID int64, gitlabProjectID *int64, path string) {
	defer func() {
		if r := recover(); r != nil {
			s.failAnalysis(analysisID, fmt.Errorf("分析执行 panic: %v", r))
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), maxAnalysisRunTimeout)
	defer cancel()

	var analysis store.CodeAnalysis
	if err := s.db.First(&analysis, analysisID).Error; err != nil {
		slog.Error("代码分析：读取记录失败（不再更新状态）", "analysis_id", store.ID(analysisID), "err", err)
		return
	}
	if err := s.db.Model(&store.CodeAnalysis{}).Where("id = ?", analysisID).
		Update("status", AnalysisStatusRunning).Error; err != nil {
		slog.Error("代码分析：置 running 失败", "analysis_id", store.ID(analysisID), "err", err)
		return
	}
	var mr gitlab.MergeRequest
	var diffs gitlab.MRDiffs
	branchMode := analysis.Branch != ""
	sshMode := s.sshCfg.Configured() && path != ""
	if sshMode {
		// SSH 通道：path 直接用（URL 解析出的项目路径），跳过按路径定位与数字 ID
		var err error
		if branchMode {
			// 分支形态：分支 vs 基线分支（merge-base 定界；基线空=仓库默认分支，
			// 见 internal/gitlab/ssh.go）
			if mr, diffs, err = gitlab.FetchBranchBySSH(ctx, s.sshCfg, path, analysis.Branch, analysis.BaseBranch); err != nil {
				s.failAnalysis(analysisID, fmt.Errorf("SSH 拉取分支失败（%s %s）: %w", path, analysis.Branch, err))
				return
			}
		} else if mr, diffs, err = gitlab.FetchMRBySSH(ctx, s.sshCfg, path, analysis.GitlabMRIID); err != nil {
			s.failAnalysis(analysisID, fmt.Errorf("SSH 拉取 MR 失败（%s !%d）: %w", path, analysis.GitlabMRIID, err))
			return
		}
	} else {
		client := s.gitlabClient()
		if client == nil {
			// SSH 通道存在时此处必为纯 IID/重新分析（无路径可用）→ 提示改完整 URL；
			// 否则是执行中 REST 配置被清空（原语义）
			if s.sshCfg.Configured() {
				s.failAnalysis(analysisID, fmt.Errorf("SSH 通道要求 MR 完整 URL 发起（纯 IID 需 HTTPS API）"))
			} else {
				s.failAnalysis(analysisID, fmt.Errorf("GitLab 出向未配置（分析中配置被清空）"))
			}
			return
		}
		// URL 发起：按路径解析 GitLab 仓库
		if gitlabProjectID == nil {
			if path == "" {
				s.failAnalysis(analysisID, fmt.Errorf("MR 仓库未定位（既无项目路径也无绑定映射）"))
				return
			}
			proj, err := client.GetProjectByPath(ctx, path)
			if err != nil {
				s.failAnalysis(analysisID, fmt.Errorf("定位 GitLab 项目失败（%s）: %w", path, err))
				return
			}
			gitlabProjectID = &proj.ID
		}
		var err error
		if branchMode {
			// 分支形态：基线分支（空=仓库默认分支）→ compare（from=基线 to=目标分支）→
			// 分支头提交元信息（REST 无 MR 元数据，头 commit 近似变更主题与作者）
			baseBranch := analysis.BaseBranch
			if baseBranch == "" {
				if baseBranch, err = client.GetProjectDefaultBranch(ctx, *gitlabProjectID); err != nil {
					s.failAnalysis(analysisID, fmt.Errorf("拉取默认分支失败（project %d）: %w", *gitlabProjectID, err))
					return
				}
			}
			var title, author string
			if title, author, err = client.GetBranchHead(ctx, *gitlabProjectID, analysis.Branch); err != nil {
				s.failAnalysis(analysisID, fmt.Errorf("拉取分支头元信息失败（%s）: %w", analysis.Branch, err))
				return
			}
			if diffs, err = client.CompareBranch(ctx, *gitlabProjectID, baseBranch, analysis.Branch); err != nil {
				s.failAnalysis(analysisID, fmt.Errorf("比较分支差异失败（%s vs %s）: %w", analysis.Branch, baseBranch, err))
				return
			}
			mr = gitlab.MergeRequest{
				Title: title, Author: author,
				SourceBranch: analysis.Branch, TargetBranch: baseBranch,
				WebURL: branchWebURL(client.BaseURL(), path, analysis.Branch),
			}
		} else {
			if mr, err = client.GetMergeRequest(ctx, *gitlabProjectID, analysis.GitlabMRIID); err != nil {
				s.failAnalysis(analysisID, fmt.Errorf("拉取 MR 详情失败（!%d）: %w", analysis.GitlabMRIID, err))
				return
			}
			if diffs, err = client.GetMRDiffs(ctx, *gitlabProjectID, analysis.GitlabMRIID); err != nil {
				s.failAnalysis(analysisID, fmt.Errorf("拉取 MR diffs 失败（!%d）: %w", analysis.GitlabMRIID, err))
				return
			}
		}
	}
	// 回填 MR/分支元信息与 diff 统计（报告与列表展示用，两通道共用）；SSH 模式无数字
	// 项目 ID，gitlab_project_id 不回填（保持 NULL，列展示无碍）
	updates := map[string]any{
		"mr_title": mr.Title, "mr_author": mr.Author,
		"source_branch": mr.SourceBranch, "target_branch": mr.TargetBranch,
		"diff_files": diffs.Files, "diff_lines": diffs.Lines, "truncated": diffs.Truncated,
		"updated_at": time.Now(),
	}
	if !sshMode {
		updates["gitlab_project_id"] = *gitlabProjectID
	}
	if err := s.db.Model(&store.CodeAnalysis{}).Where("id = ?", analysisID).Updates(updates).Error; err != nil {
		s.failAnalysis(analysisID, fmt.Errorf("回填 MR 元信息失败: %w", err))
		return
	}
	// AI 审查（分块全量，map-reduce，见 codeanalysis_chunk.go）：diff 已按文件 patch 化
	// → 聚合为体积可控的块 → 每块独立送审（小并发）→ 归并整体结论；块级失败整体失败
	//（错误带块序号），归并失败降级拼接不失败。
	rt := s.aiRuntime()
	if rt.Provider == nil {
		s.failAnalysis(analysisID, fmt.Errorf("AI Provider 未配置（分析中配置被清空）"))
		return
	}
	dims := make([]prompts.DimensionPrompt, 0, len(analysis.Dimensions))
	for _, d := range analysis.Dimensions {
		dims = append(dims, prompts.DimensionPrompt{Key: d.Key, Label: d.Label, Value: d.Value})
	}
	chunks := buildDiffChunks(diffs.Patches, chunkMaxBytes, chunkMaxLines)
	if len(chunks) == 0 {
		// 空 diff（无变更内容）：直接 done，不消耗 AI 调用
		if err := s.db.Model(&store.CodeAnalysis{}).Where("id = ?", analysisID).Updates(map[string]any{
			"status": AnalysisStatusDone, "summary_md": "本次变更无代码 diff，未进行 AI 审查。",
			"findings":      store.FindingList{},
			"provider_type": rt.Type, "model": rt.Model, "error": nil,
			"updated_at": time.Now(),
		}).Error; err != nil {
			s.failAnalysis(analysisID, fmt.Errorf("落库分析结果失败: %w", err))
		}
		return
	}
	// 执行超时按块数伸缩（嵌套 WithTimeout 取外层硬上限与伸缩值的较小者）
	runCtx, runCancel := context.WithTimeout(ctx, chunkedAnalysisTimeout(len(chunks)))
	defer runCancel()
	summary, findings, err := runAIReview(runCtx, rt, mr, dims, chunks)
	if err != nil {
		s.failAnalysis(analysisID, err)
		return
	}
	if err := s.db.Model(&store.CodeAnalysis{}).Where("id = ?", analysisID).Updates(map[string]any{
		"status": AnalysisStatusDone, "summary_md": summary,
		"findings":      store.FindingList(findings),
		"provider_type": rt.Type, "model": rt.Model, "error": nil,
		"updated_at": time.Now(),
	}).Error; err != nil {
		s.failAnalysis(analysisID, fmt.Errorf("落库分析结果失败: %w", err))
		return
	}
}

// failAnalysis 把分析记录置 failed（error 文案截断 2048，同生成会话语义）；状态更新
// 失败仅记日志（记录可能已被删除）。
func (s *CodeAnalysisService) failAnalysis(analysisID int64, err error) {
	msg := truncateRunes(err.Error(), maxSessionErrorRunes)
	if uerr := s.db.Model(&store.CodeAnalysis{}).Where("id = ?", analysisID).
		Updates(map[string]any{"status": AnalysisStatusFailed, "error": msg, "updated_at": time.Now()}).Error; uerr != nil {
		slog.Error("代码分析：置 failed 失败", "analysis_id", store.ID(analysisID), "err", uerr)
	}
}

// reviewOutput parseReviewOutput 的目标结构（模型约定输出：{"summary":string,"findings":[...]}）。
type reviewOutput struct {
	Summary  string          `json:"summary"`
	Findings []store.Finding `json:"findings"`
}

// parseReviewOutput 宽松解析模型的审查输出（对象，区别于生成会话的数组）：剥围栏
// （ai.StripCodeFences）→ 截取首个 '{' 到末个 '}' 的子串 → Unmarshal。findings 的
// severity 非法值归一为 P3（保证报告渲染稳定，不因模型越界整体失败）。
func parseReviewOutput(raw string) (string, []store.Finding, error) {
	s := ai.StripCodeFences(raw)
	if s == "" {
		return "", nil, fmt.Errorf("模型输出为空")
	}
	start, end := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if start < 0 || end < start {
		return "", nil, fmt.Errorf("模型输出中未找到 JSON 对象")
	}
	var out reviewOutput
	if err := json.Unmarshal([]byte(s[start:end+1]), &out); err != nil {
		return "", nil, fmt.Errorf("解析模型 JSON 输出失败: %w", err)
	}
	for i := range out.Findings {
		switch out.Findings[i].Severity {
		case "P0", "P1", "P2", "P3":
		default:
			out.Findings[i].Severity = "P3"
		}
	}
	if out.Findings == nil {
		out.Findings = []store.Finding{}
	}
	return out.Summary, out.Findings, nil
}

// loadForAuth 加载分析记录并按其所属项目做权限判定（不存在 → 404；路径项目与记录所属
// 项目不一致 → 404（不泄露存在性，REST 嵌套路径语义）；权限语义见 authz.go）。
func (s *CodeAnalysisService) loadForAuth(id *Identity, projectID, analysisID int64, action string) (*store.CodeAnalysis, error) {
	var analysis store.CodeAnalysis
	if err := s.db.First(&analysis, analysisID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("查询分析记录: %w", err)
	}
	if analysis.ProjectID != projectID {
		return nil, ErrNotFound
	}
	if err := authorizeProjectResource(s.db, id, analysis.ProjectID, ResCodes, action); err != nil {
		return nil, err
	}
	return &analysis, nil
}
