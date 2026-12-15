// GitLab webhook 事件载荷（M4-3 入向同步）：仅解析用到的字段，字段缺失按零值容忍
//（未知事件类型由 service 层忽略）。经 OpenAPI x-go-type 复用为 API 层请求体类型
//（同 store.CaseStep 模式）。结构对照 GitLab webhook 文档的 issue/note 事件。

package gitlab

import "time"

// WebhookEvent GitLab webhook 事件载荷。ObjectKind：issue/note（其余忽略）；
// issue 事件的 action 在顶层与 object_attributes.action 两处均可能出现（GitLab 版本差异，两者取或）。
type WebhookEvent struct {
	ObjectKind string `json:"object_kind"`
	// Action 顶层动作（issue 事件：open/close/reopen/update）
	Action string `json:"action"`
	// Project 事件所属 GitLab 项目（单项目映射判定用）
	Project struct {
		ID int64 `json:"id"`
	} `json:"project"`
	// ObjectAttributes issue 主体或 note 主体（按 object_kind 解释）
	ObjectAttributes struct {
		// issue 字段
		IID         int64     `json:"iid"`
		Title       string    `json:"title"`
		Description string    `json:"description"`
		State       string    `json:"state"` // opened/closed
		Action      string    `json:"action"`
		UpdatedAt   time.Time `json:"updated_at"` // 后写优先比较基准
		// note 字段
		ID           int64  `json:"id"` // note id（幂等键）
		Note         string `json:"note"`
		NoteableType string `json:"noteable_type"` // Issue/MergeRequest/Snippet...
	} `json:"object_attributes"`
	// Issue note 事件关联的 issue（issue 事件无此键）
	Issue struct {
		IID   int64  `json:"iid"`
		Title string `json:"title"`
	} `json:"issue"`
	// User 触发事件的 GitLab 用户
	User struct {
		Name     string `json:"name"`
		Username string `json:"username"`
	} `json:"user"`
}
