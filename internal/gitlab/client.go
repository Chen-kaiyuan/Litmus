// Package gitlab 提供 GitLab REST API v4 客户端与 webhook 事件载荷（纯库，不依赖 API 路由）：
// 仅用标准库直调 issues 相关接口（建 issue/改状态/发 note）与 MR 相关接口（M7 代码分析：
// 按路径查项目/取 MR 详情/全量分页拉 MR diffs 并按文件 patch 化），Bearer api_token 鉴权。
// 错误分类：HTTP 非 2xx 返回 HTTPError（带状态码+响应摘要，token 脱敏防泄漏进日志），
// 网络错误由 http.Client 透传（含 10s 默认超时）。风格参照 internal/feishu。
package gitlab

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// 默认请求超时与错误摘要/响应体读取上限。
const (
	defaultTimeout   = 10 * time.Second
	snippetLimit     = 512
	maxResponseBytes = 1 << 20
)

// HTTPError GitLab 接口返回非 2xx：带操作标识、状态码与脱敏后的响应摘要。
type HTTPError struct {
	Op         string
	StatusCode int
	Snippet    string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("GitLab 接口（%s）返回非成功状态 %d: %s", e.Op, e.StatusCode, e.Snippet)
}

// 接口标识（用于错误定位与 HTTPError.Op）。
const (
	opCreateIssue   = "create_issue"
	opUpdateIssue   = "update_issue"
	opCreateNote    = "create_note"
	opGetProject    = "get_project"
	opGetMergeReq   = "get_merge_request"
	opGetMRDiffs    = "get_mr_diffs"
	opGetDefBranch  = "get_project_default_branch"
	opGetBranchHead = "get_branch_head"
	opCompareBranch = "compare_branch"
)

// Project GitLab 项目基本信息（按路径定位仓库，M7 代码分析用）。
type Project struct {
	ID                int64  `json:"id"`
	Name              string `json:"name"`
	PathWithNamespace string `json:"path_with_namespace"`
}

// MergeRequest GitLab MR 元信息（M7 代码分析用：发起分析后回填分析记录）。
type MergeRequest struct {
	IID          int64
	Title        string
	Author       string
	SourceBranch string
	TargetBranch string
	WebURL       string
	State        string
}

// GetProjectByPath 按项目路径查 GitLab 项目（路径形如 group/proj，URL 编码为单个
// 路径段）；M7 代码分析：完整 MR URL 解析出的路径 → 项目 ID。
func (c *Client) GetProjectByPath(ctx context.Context, path string) (Project, error) {
	u := c.baseURL + "/api/v4/projects/" + url.PathEscape(path)
	b, err := c.do(ctx, opGetProject, http.MethodGet, u, nil)
	if err != nil {
		return Project{}, err
	}
	var p Project
	if err := json.Unmarshal(b, &p); err != nil {
		return Project{}, fmt.Errorf("解析 GitLab 项目响应失败: %w（响应摘要: %s）", err, snippet(c.redact(string(b))))
	}
	if p.ID <= 0 {
		return Project{}, fmt.Errorf("GitLab 项目响应缺少 id（响应摘要: %s）", snippet(c.redact(string(b))))
	}
	return p, nil
}

// GetMergeRequest 取指定项目的 MR 元信息（标题/作者/分支/WebURL/状态）。
func (c *Client) GetMergeRequest(ctx context.Context, projectID, mrIID int64) (MergeRequest, error) {
	b, err := c.do(ctx, opGetMergeReq, http.MethodGet, c.mrPath(projectID, mrIID), nil)
	if err != nil {
		return MergeRequest{}, err
	}
	var parsed struct {
		IID    int64  `json:"iid"`
		Title  string `json:"title"`
		Author struct {
			Name string `json:"name"`
		} `json:"author"`
		SourceBranch string `json:"source_branch"`
		TargetBranch string `json:"target_branch"`
		WebURL       string `json:"web_url"`
		State        string `json:"state"`
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		return MergeRequest{}, fmt.Errorf("解析 GitLab MR 响应失败: %w（响应摘要: %s）", err, snippet(c.redact(string(b))))
	}
	if parsed.IID <= 0 {
		return MergeRequest{}, fmt.Errorf("GitLab MR 响应缺少 iid（响应摘要: %s）", snippet(c.redact(string(b))))
	}
	return MergeRequest{
		IID: parsed.IID, Title: parsed.Title, Author: parsed.Author.Name,
		SourceBranch: parsed.SourceBranch, TargetBranch: parsed.TargetBranch,
		WebURL: parsed.WebURL, State: parsed.State,
	}, nil
}

// GetMRDiffs 全量分页拉取 MR 的 diffs（per_page=100 累积，最大页数兜底），逐条目转
// 为按文件 patch 后统一累积（accumulateMRDiffs：统计全量文件数/行数；单文件超 500KB
// 内部截断；保留内容超 64MB 安全上限后仅计数）。本页条目数不足 per_page 视为末页
// （GitLab 分页语义）；拉满最大页数仍是满页时置 truncated（可能仍有剩余页未拉全）。
func (c *Client) GetMRDiffs(ctx context.Context, projectID, mrIID int64) (MRDiffs, error) {
	files := make([]FilePatch, 0, 64)
	for page := 1; page <= mrDiffsMaxPages; page++ {
		u := c.mrPath(projectID, mrIID) + "/diffs?per_page=" + strconv.Itoa(mrDiffsPerPage) +
			"&page=" + strconv.Itoa(page)
		body, err := c.doLimit(ctx, opGetMRDiffs, http.MethodGet, u, nil, diffsMaxResponseBytes)
		if err != nil {
			return MRDiffs{}, err
		}
		var items []struct {
			NewPath string `json:"new_path"`
			OldPath string `json:"old_path"`
			Diff    string `json:"diff"`
		}
		if err := json.Unmarshal(body, &items); err != nil {
			return MRDiffs{}, fmt.Errorf("解析 GitLab MR diffs 响应失败: %w（响应摘要: %s）", err, snippet(c.redact(string(body))))
		}
		if len(items) == 0 {
			break
		}
		for _, it := range items {
			path := it.NewPath
			if path == "" {
				path = it.OldPath
			}
			files = append(files, FilePatch{Path: path, Patch: it.Diff})
		}
		if len(items) < mrDiffsPerPage {
			break
		}
		if page == mrDiffsMaxPages {
			// 兜底上限：满页结束，无法确认是否还有剩余页，按未拉全标记
			out := accumulateMRDiffs(files)
			out.Truncated = true
			return out, nil
		}
	}
	return accumulateMRDiffs(files), nil
}

// GetProjectDefaultBranch 取项目的默认分支名（GET /projects/:id 的 default_branch 字段；
// 分支输入形态的代码分析定界用——target 侧基准）。
func (c *Client) GetProjectDefaultBranch(ctx context.Context, projectID int64) (string, error) {
	u := c.baseURL + "/api/v4/projects/" + strconv.FormatInt(projectID, 10)
	b, err := c.do(ctx, opGetDefBranch, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	var parsed struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		return "", fmt.Errorf("解析 GitLab 项目响应失败: %w（响应摘要: %s）", err, snippet(c.redact(string(b))))
	}
	if parsed.DefaultBranch == "" {
		return "", fmt.Errorf("GitLab 项目响应缺少 default_branch（响应摘要: %s）", snippet(c.redact(string(b))))
	}
	return parsed.DefaultBranch, nil
}

// GetBranchHead 取分支头提交的标题与作者（GET /projects/:id/repository/commits
// ?ref_name=<branch>&per_page=1 取首条）——分支输入形态无 MR 元数据，用头 commit 近似
// 变更主题与作者；分支不存在时 GitLab 返回 404（HTTPError 透传，错误已含接口上下文）。
func (c *Client) GetBranchHead(ctx context.Context, projectID int64, branch string) (title, author string, err error) {
	u := c.baseURL + "/api/v4/projects/" + strconv.FormatInt(projectID, 10) +
		"/repository/commits?ref_name=" + url.QueryEscape(branch) + "&per_page=1"
	b, err := c.do(ctx, opGetBranchHead, http.MethodGet, u, nil)
	if err != nil {
		return "", "", err
	}
	var items []struct {
		Title      string `json:"title"`
		AuthorName string `json:"author_name"`
	}
	if err := json.Unmarshal(b, &items); err != nil {
		return "", "", fmt.Errorf("解析 GitLab 分支提交响应失败: %w（响应摘要: %s）", err, snippet(c.redact(string(b))))
	}
	if len(items) == 0 {
		return "", "", fmt.Errorf("GitLab 分支 %q 无提交（响应摘要: %s）", branch, snippet(c.redact(string(b))))
	}
	return items[0].Title, items[0].AuthorName, nil
}

// CompareBranch 比较两个 ref 的差异（GET /projects/:id/repository/compare?from=&to= 的
// diffs 数组直接取，无分页），逐条目转为按文件 patch 统一累积——截断语义同 GetMRDiffs
// （单文件 500KB 内部截断、64MB 总量上限、大响应放宽读取）。分支输入形态的代码分析用
// （from=默认分支、to=目标分支）；注意 REST compare 为两点 diff，默认分支已前进场景与
// SSH 通道的 merge-base 三点定界存在已知偏差（from 侧新改动以反向 hunk 呈现）。
// compare_timeout=true（分支间差异过大）返回明确错误。
func (c *Client) CompareBranch(ctx context.Context, projectID int64, from, to string) (MRDiffs, error) {
	u := c.baseURL + "/api/v4/projects/" + strconv.FormatInt(projectID, 10) +
		"/repository/compare?from=" + url.QueryEscape(from) + "&to=" + url.QueryEscape(to)
	b, err := c.doLimit(ctx, opCompareBranch, http.MethodGet, u, nil, diffsMaxResponseBytes)
	if err != nil {
		return MRDiffs{}, err
	}
	var parsed struct {
		Diffs []struct {
			NewPath string `json:"new_path"`
			OldPath string `json:"old_path"`
			Diff    string `json:"diff"`
		} `json:"diffs"`
		CompareTimeout bool `json:"compare_timeout"`
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		return MRDiffs{}, fmt.Errorf("解析 GitLab compare 响应失败: %w（响应摘要: %s）", err, snippet(c.redact(string(b))))
	}
	if parsed.CompareTimeout {
		return MRDiffs{}, fmt.Errorf("比较超时（分支间差异过大）")
	}
	files := make([]FilePatch, 0, len(parsed.Diffs))
	for _, it := range parsed.Diffs {
		path := it.NewPath
		if path == "" {
			path = it.OldPath
		}
		files = append(files, FilePatch{Path: path, Patch: it.Diff})
	}
	return accumulateMRDiffs(files), nil
}

// countLines 统计文本行数（按 \n 计数，末尾无换行的残行也计一行）。
func countLines(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

// mrPath 拼项目 merge requests 接口路径（单个 MR 详情）。
func (c *Client) mrPath(projectID, mrIID int64) string {
	return c.baseURL + "/api/v4/projects/" + strconv.FormatInt(projectID, 10) +
		"/merge_requests/" + strconv.FormatInt(mrIID, 10)
}

// Client GitLab API 客户端；不绑定项目（多项目映射模式，M6 起）：目标项目由各方法入参
// projectID 指定（service 层按 projects.gitlab_project_id 映射传入），方法可并发调用。
type Client struct {
	baseURL  string
	apiToken string
	http     *http.Client
}

// NewClient 构造 GitLab 客户端；配置完整性（baseURL/apiToken 非空）由调用方
// （service 层按 settings 快照构建，未配置不构造）校验，此处信任入参。baseURL 尾部斜杠会被去除。
func NewClient(baseURL, apiToken string) *Client {
	return &Client{
		baseURL:  strings.TrimSuffix(baseURL, "/"),
		apiToken: apiToken,
		http:     &http.Client{Timeout: defaultTimeout},
	}
}

// BaseURL 返回构造时传入的 GitLab 根地址（日志展示用，非敏感）。
func (c *Client) BaseURL() string {
	return c.baseURL
}

// CreateIssue 在指定项目建 issue（title/description/labels），返回 issue iid
// （回填 defects.gitlab_issue_iid）。
func (c *Client) CreateIssue(ctx context.Context, projectID int64, title, description string, labels []string) (int64, error) {
	if labels == nil {
		labels = []string{}
	}
	body, err := json.Marshal(map[string]any{
		"title":       title,
		"description": description,
		"labels":      labels,
	})
	if err != nil {
		return 0, fmt.Errorf("构造 GitLab 建 issue 请求失败: %w", err)
	}
	b, err := c.do(ctx, opCreateIssue, http.MethodPost, c.issuePath(projectID, ""), body)
	if err != nil {
		return 0, err
	}
	var parsed struct {
		IID int64 `json:"iid"`
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		return 0, fmt.Errorf("解析 GitLab 建 issue 响应失败: %w（响应摘要: %s）", err, snippet(c.redact(string(b))))
	}
	if parsed.IID <= 0 {
		return 0, fmt.Errorf("GitLab 建 issue 响应缺少 iid（响应摘要: %s）", snippet(c.redact(string(b))))
	}
	return parsed.IID, nil
}

// UpdateIssueState 改指定项目 issue 状态（state_event: close/reopen）。对已处于目标态的
// issue GitLab 幂等处理（返回 200 状态不变），故 close/reopen 均无条件发送。
func (c *Client) UpdateIssueState(ctx context.Context, projectID, iid int64, stateEvent string) error {
	body, err := json.Marshal(map[string]string{"state_event": stateEvent})
	if err != nil {
		return fmt.Errorf("构造 GitLab 改状态请求失败: %w", err)
	}
	_, err = c.do(ctx, opUpdateIssue, http.MethodPut, c.issuePath(projectID, "/"+strconv.FormatInt(iid, 10)), body)
	return err
}

// CreateIssueNote 向指定项目 issue 发评论（body）。
func (c *Client) CreateIssueNote(ctx context.Context, projectID, iid int64, body string) error {
	payload, err := json.Marshal(map[string]string{"body": body})
	if err != nil {
		return fmt.Errorf("构造 GitLab 评论请求失败: %w", err)
	}
	_, err = c.do(ctx, opCreateNote, http.MethodPost, c.issuePath(projectID, "/"+strconv.FormatInt(iid, 10)+"/notes"), payload)
	return err
}

// issuePath 拼项目 issues 接口路径（suffix 为 "/{iid}..." 或空）。
func (c *Client) issuePath(projectID int64, suffix string) string {
	return c.baseURL + "/api/v4/projects/" + strconv.FormatInt(projectID, 10) + "/issues" + suffix
}

// do 发送请求并返回响应体：固定 Bearer 头，body 按 JSON 发送；HTTP 非 2xx 或读流失败
// 返回带脱敏摘要的错误；网络错误由 client.Do 透传（errors.As 可判超时等）。
// 响应体读取上限取通用 maxResponseBytes。
func (c *Client) do(ctx context.Context, op, method, u string, body []byte) ([]byte, error) {
	return c.doLimit(ctx, op, method, u, body, maxResponseBytes)
}

// doLimit 同 do，limit 为响应体读取字节上限（diffs/compare 等大响应接口专用，
// 见 diffsMaxResponseBytes）。
func (c *Client) doLimit(ctx context.Context, op, method, u string, body []byte, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("构造 GitLab 请求失败（%s）: %w", op, err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Authorization", "Bearer "+c.apiToken)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 GitLab 接口失败（%s）: %w", op, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, fmt.Errorf("读取 GitLab 响应失败（%s）: %w", op, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &HTTPError{Op: op, StatusCode: resp.StatusCode, Snippet: snippet(c.redact(string(b)))}
	}
	return b, nil
}

// redact 将 api_token 替换为 ***（密钥可能被错误响应回显，防泄漏进日志）。
func (c *Client) redact(s string) string {
	if c.apiToken == "" {
		return s
	}
	return strings.ReplaceAll(s, c.apiToken, "***")
}

// snippet 截断文本作为错误信息中的响应体摘要。
func snippet(s string) string {
	if len(s) > snippetLimit {
		return s[:snippetLimit] + "...（截断）"
	}
	return s
}
