// 代码分析维度字典（M7 页面设置）：analysis_dimensions 表的 admin-only CRUD 与启动种子。
// 维度是发起分析时可选的审查维度下拉（如 客户端[android/iOS/RD]、版本[1.1.6/1.1.8]），
// 发起时按字典解析为快照落分析记录（code_analyses.dimensions），字典后续改动/删除不
// 影响历史报告（无外键）。管理仅全局管理员（/api/v1/code/dimensions 四端点，照 job_roles
// 模式：严格校验、key 撞名 409、种子幂等）。种子：客户端 + 版本 两项。
package service

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 维度字典字段限制。
const (
	MaxAnalysisDimLabelLen  = 64 // label 长度上限（字符）
	MaxAnalysisDimKeyLen    = 32 // key 长度上限（字符）
	MaxAnalysisDimOptions   = 32 // 枚举值个数上限
	MaxAnalysisDimOptionLen = 64 // 枚举值长度上限（字符）
	MaxAnalysisDimSortAbs   = 1 << 20
)

// analysisDimKeyRe 维度 key 格式（小写字母开头，字母/数字/下划线；受限字符集保证
// 列表筛选的 JSON LIKE 匹配无通配注入风险）。
var analysisDimKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// defaultAnalysisDims 启动种子：客户端（android/iOS/RD）+ 版本（1.1.6/1.1.8）。
var defaultAnalysisDims = []store.AnalysisDimension{
	{Key: "client", Label: "客户端", Sort: 1, Options: store.DimensionOptionList{
		{Value: "android", Sort: 1}, {Value: "iOS", Sort: 2}, {Value: "RD", Sort: 3},
	}},
	{Key: "version", Label: "版本", Sort: 2, Options: store.DimensionOptionList{
		{Value: "1.1.6", Sort: 1}, {Value: "1.1.8", Sort: 2},
	}},
}

// EnsureAnalysisDims 服务启动时调用（EnsureJobRoles 之后）：幂等种子——逐项查 key
// 不存在才插入（ID 用 NewID()，种子不记创建者）。
func EnsureAnalysisDims(db *gorm.DB) error {
	for _, dim := range defaultAnalysisDims {
		var count int64
		if err := db.Model(&store.AnalysisDimension{}).Where("key = ?", dim.Key).Count(&count).Error; err != nil {
			return fmt.Errorf("查询维度字典: %w", err)
		}
		if count > 0 {
			continue
		}
		if err := db.Create(&store.AnalysisDimension{
			Key: dim.Key, Label: dim.Label, Sort: dim.Sort, Options: dim.Options,
		}).Error; err != nil {
			return fmt.Errorf("种子维度「%s」: %w", dim.Key, err)
		}
	}
	return nil
}

// AnalysisDimService 维度字典管理服务。
type AnalysisDimService struct {
	db *gorm.DB
}

// NewAnalysisDimService 构造维度字典服务。
func NewAnalysisDimService(db *gorm.DB) *AnalysisDimService {
	return &AnalysisDimService{db: db}
}

// AnalysisDimInput 创建维度入参（sort 缺省 0；options 至少 1 个）。
type AnalysisDimInput struct {
	Key     string
	Label   string
	Sort    int
	Options []store.DimensionOption
}

// AnalysisDimPatch 更新入参（nil 字段不修改；key/label/sort/options 至少其一，
// key 传值即改名，撞名 409；options 非 nil 整体替换并校验）。
type AnalysisDimPatch struct {
	Key     *string
	Label   *string
	Sort    *int
	Options []store.DimensionOption
}

// ListAnalysisDims 字典列表（所有登录用户可读——发起分析页维度下拉的数据源；按 sort 升序、id 升序）。
func (s *AnalysisDimService) ListAnalysisDims(actor *Identity) ([]store.AnalysisDimension, error) {
	var dims []store.AnalysisDimension
	if err := s.db.Order("sort").Order("id").Find(&dims).Error; err != nil {
		return nil, fmt.Errorf("查询维度字典列表: %w", err)
	}
	return dims, nil
}

// CreateAnalysisDim 新增维度（仅全局管理员；key 全局唯一，撞名 409）。
func (s *AnalysisDimService) CreateAnalysisDim(actor *Identity, in AnalysisDimInput) (*store.AnalysisDimension, error) {
	if err := RequireAdmin(actor); err != nil {
		return nil, err
	}
	key, err := validateAnalysisDimKey(in.Key)
	if err != nil {
		return nil, err
	}
	label, err := validateAnalysisDimLabel(in.Label)
	if err != nil {
		return nil, err
	}
	if err := validateAnalysisDimSort(in.Sort); err != nil {
		return nil, err
	}
	options, err := validateAnalysisDimOptions(in.Options)
	if err != nil {
		return nil, err
	}
	dim := store.AnalysisDimension{Key: key, Label: label, Sort: in.Sort, Options: options}
	if actor != nil {
		uid := actor.UserID
		dim.CreatedBy = &uid // 手动创建记创建者（种子写入为 NULL）
	}
	if err := s.db.Create(&dim).Error; err != nil {
		if isDuplicateError(err) {
			return nil, fmt.Errorf("%w: 维度 key「%s」已存在", ErrConflict, key)
		}
		return nil, fmt.Errorf("创建维度: %w", err)
	}
	return &dim, nil
}

// UpdateAnalysisDim 改 key/label/sort/options（仅全局管理员；至少其一；新 key 撞名 409；
// options 非 nil 整体替换）。历史分析不受影响（快照已固化）。
func (s *AnalysisDimService) UpdateAnalysisDim(actor *Identity, dimID int64, p AnalysisDimPatch) (*store.AnalysisDimension, error) {
	if err := RequireAdmin(actor); err != nil {
		return nil, err
	}
	if p.Key == nil && p.Label == nil && p.Sort == nil && p.Options == nil {
		return nil, fmt.Errorf("%w: 至少提供 key / label / sort / options 之一", ErrInvalidArgument)
	}
	if p.Key != nil {
		if _, err := validateAnalysisDimKey(*p.Key); err != nil {
			return nil, err
		}
	}
	if p.Label != nil {
		if _, err := validateAnalysisDimLabel(*p.Label); err != nil {
			return nil, err
		}
	}
	if p.Sort != nil {
		if err := validateAnalysisDimSort(*p.Sort); err != nil {
			return nil, err
		}
	}
	if p.Options != nil {
		if _, err := validateAnalysisDimOptions(p.Options); err != nil {
			return nil, err
		}
	}
	var dim store.AnalysisDimension
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.First(&dim, dimID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return fmt.Errorf("查询维度: %w", err)
		}
		updates := map[string]any{"updated_at": time.Now()}
		if p.Key != nil {
			updates["key"] = *p.Key
		}
		if p.Label != nil {
			updates["label"] = *p.Label
		}
		if p.Sort != nil {
			updates["sort"] = *p.Sort
		}
		if p.Options != nil {
			updates["options"] = store.DimensionOptionList(p.Options)
		}
		if err := tx.Model(&store.AnalysisDimension{}).Where("id = ?", dimID).
			Updates(updates).Error; err != nil {
			if isDuplicateError(err) {
				key := *p.Key
				if p.Key == nil {
					key = dim.Key
				}
				return fmt.Errorf("%w: 维度 key「%s」已存在", ErrConflict, key)
			}
			return fmt.Errorf("更新维度: %w", err)
		}
		if p.Key != nil {
			dim.Key = *p.Key
		}
		if p.Label != nil {
			dim.Label = *p.Label
		}
		if p.Sort != nil {
			dim.Sort = *p.Sort
		}
		if p.Options != nil {
			dim.Options = p.Options
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &dim, nil
}

// DeleteAnalysisDim 删除维度（仅全局管理员；无被引用外键——分析记录存快照，直接删）。
func (s *AnalysisDimService) DeleteAnalysisDim(actor *Identity, dimID int64) error {
	if err := RequireAdmin(actor); err != nil {
		return err
	}
	res := s.db.Delete(&store.AnalysisDimension{}, dimID)
	if res.Error != nil {
		return fmt.Errorf("删除维度: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// validateAnalysisDimKey 校验维度 key（格式受限，见 analysisDimKeyRe）。
func validateAnalysisDimKey(key string) (string, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", fmt.Errorf("%w: 维度 key 不能为空", ErrInvalidArgument)
	}
	if len([]rune(key)) > MaxAnalysisDimKeyLen || !analysisDimKeyRe.MatchString(key) {
		return "", fmt.Errorf("%w: 维度 key %q 非法（小写字母开头，仅小写字母/数字/下划线，≤%d 字符）",
			ErrInvalidArgument, key, MaxAnalysisDimKeyLen)
	}
	return key, nil
}

// validateAnalysisDimLabel 校验维度展示名（trim / 非空 / ≤64 字符）。
func validateAnalysisDimLabel(label string) (string, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		return "", fmt.Errorf("%w: 维度名不能为空", ErrInvalidArgument)
	}
	if len([]rune(label)) > MaxAnalysisDimLabelLen {
		return "", fmt.Errorf("%w: 维度名不能超过 %d 字符", ErrInvalidArgument, MaxAnalysisDimLabelLen)
	}
	return label, nil
}

// validateAnalysisDimSort 校验排序值（|sort| 上限防溢出语义混乱）。
func validateAnalysisDimSort(sort int) error {
	if sort > MaxAnalysisDimSortAbs || sort < -MaxAnalysisDimSortAbs {
		return fmt.Errorf("%w: 排序值超范围（|%d| 以内）", ErrInvalidArgument, MaxAnalysisDimSortAbs)
	}
	return nil
}

// validateAnalysisDimOptions 校验枚举值列表（创建/替换时至少 1 个；≤32 个；每个 value
// trim 后非空且 ≤64 字符；同 value 重复 400）。
func validateAnalysisDimOptions(options []store.DimensionOption) ([]store.DimensionOption, error) {
	if len(options) == 0 {
		return nil, fmt.Errorf("%w: 枚举值至少 1 个", ErrInvalidArgument)
	}
	if len(options) > MaxAnalysisDimOptions {
		return nil, fmt.Errorf("%w: 枚举值不能超过 %d 个", ErrInvalidArgument, MaxAnalysisDimOptions)
	}
	seen := make(map[string]struct{}, len(options))
	out := make([]store.DimensionOption, 0, len(options))
	for _, o := range options {
		v := strings.TrimSpace(o.Value)
		if v == "" {
			return nil, fmt.Errorf("%w: 枚举值不能为空", ErrInvalidArgument)
		}
		if len([]rune(v)) > MaxAnalysisDimOptionLen {
			return nil, fmt.Errorf("%w: 枚举值不能超过 %d 字符", ErrInvalidArgument, MaxAnalysisDimOptionLen)
		}
		if _, dup := seen[v]; dup {
			return nil, fmt.Errorf("%w: 枚举值 %q 重复", ErrInvalidArgument, v)
		}
		seen[v] = struct{}{}
		if err := validateAnalysisDimSort(o.Sort); err != nil {
			return nil, err
		}
		out = append(out, store.DimensionOption{Value: v, Sort: o.Sort})
	}
	return out, nil
}
