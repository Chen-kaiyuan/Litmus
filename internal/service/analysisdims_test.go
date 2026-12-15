package service

import (
	"errors"
	"strings"
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// TestEnsureAnalysisDimsSeedIdempotent 启动种子幂等：首跑落 client/version 两项（内容
// 与 defaultAnalysisDims 一致），重复执行不新增不覆盖；管理员改名后再跑也不回弹。
func TestEnsureAnalysisDimsSeedIdempotent(t *testing.T) {
	db := newTestDB(t)

	if err := EnsureAnalysisDims(db); err != nil {
		t.Fatalf("首跑种子失败: %v", err)
	}
	var dims []store.AnalysisDimension
	if err := db.Order("sort").Find(&dims).Error; err != nil {
		t.Fatalf("查询维度字典失败: %v", err)
	}
	if len(dims) != 2 {
		t.Fatalf("种子条数 = %d, 期望 2: %+v", len(dims), dims)
	}
	client, version := dims[0], dims[1]
	if client.Key != "client" || client.Label != "客户端" || client.Sort != 1 || len(client.Options) != 3 ||
		client.Options[0].Value != "android" || client.Options[1].Value != "iOS" || client.Options[2].Value != "RD" {
		t.Fatalf("client 种子内容异常: %+v", client)
	}
	if version.Key != "version" || version.Label != "版本" || version.Sort != 2 || len(version.Options) != 2 ||
		version.Options[0].Value != "1.1.6" || version.Options[1].Value != "1.1.8" {
		t.Fatalf("version 种子内容异常: %+v", version)
	}
	if client.CreatedBy != nil {
		t.Fatalf("种子不记创建者（应为 NULL）: %v", client.CreatedBy)
	}

	// 幂等：重复执行不新增（仍 2 条）
	if err := EnsureAnalysisDims(db); err != nil {
		t.Fatalf("重复种子失败: %v", err)
	}
	var count int64
	db.Model(&store.AnalysisDimension{}).Count(&count)
	if count != 2 {
		t.Fatalf("重复种子后条数 = %d, 期望 2", count)
	}

	// 管理员改名后再跑：不覆盖库内值（DB 有值优先）
	if err := db.Model(&store.AnalysisDimension{}).Where("key = ?", "client").
		Update("label", "自定义端").Error; err != nil {
		t.Fatalf("修改种子失败: %v", err)
	}
	if err := EnsureAnalysisDims(db); err != nil {
		t.Fatalf("改名后再跑种子失败: %v", err)
	}
	var got store.AnalysisDimension
	db.Where("key = ?", "client").First(&got)
	if got.Label != "自定义端" {
		t.Fatalf("种子重跑不应覆盖管理员修改: label=%q", got.Label)
	}
}

// TestValidateAnalysisDimKey 维度 key 校验：格式受限（小写字母开头，字母/数字/下划线，
// ≤32 字符），trim 后返回。
func TestValidateAnalysisDimKey(t *testing.T) {
	for _, key := range []string{"client", "a", "ab_1", "v1_2_3", "  client  "} {
		got, err := validateAnalysisDimKey(key)
		if err != nil {
			t.Errorf("合法 key %q 不应报错: %v", key, err)
			continue
		}
		if want := strings.TrimSpace(key); got != want {
			t.Errorf("key %q 校验后 = %q, 期望 trim 为 %q", key, got, want)
		}
	}
	for _, key := range []string{
		"", "   ", "Client", "1client", "_client", "client-x", "客户端",
		strings.Repeat("a", 33), "CLIENT", "client.X",
	} {
		if _, err := validateAnalysisDimKey(key); err == nil || !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("非法 key %q 应报 ErrInvalidArgument, got %v", key, err)
		}
	}
}

// TestValidateAnalysisDimLabel 维度展示名校验：trim / 非空 / ≤64 字符。
func TestValidateAnalysisDimLabel(t *testing.T) {
	for _, label := range []string{"客户端", "  版本  ", "a"} {
		if _, err := validateAnalysisDimLabel(label); err != nil {
			t.Errorf("合法 label %q 不应报错: %v", label, err)
		}
	}
	got, err := validateAnalysisDimLabel("  客户端  ")
	if err != nil || got != "客户端" {
		t.Errorf("label 应 trim: got (%q, %v)", got, err)
	}
	for _, label := range []string{"", "   ", strings.Repeat("端", 65)} {
		if _, err := validateAnalysisDimLabel(label); err == nil || !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("非法 label（长度 %d）应报 ErrInvalidArgument", len([]rune(label)))
		}
	}
	// 恰好 64 字符边界通过
	if _, err := validateAnalysisDimLabel(strings.Repeat("端", MaxAnalysisDimLabelLen)); err != nil {
		t.Errorf("64 字符 label 应通过: %v", err)
	}
}

// TestValidateAnalysisDimSort 排序值校验：|sort| ≤ 1<<20，边界值通过、越界报错。
func TestValidateAnalysisDimSort(t *testing.T) {
	for _, sort := range []int{0, 1, -1, MaxAnalysisDimSortAbs, -MaxAnalysisDimSortAbs} {
		if err := validateAnalysisDimSort(sort); err != nil {
			t.Errorf("合法 sort %d 不应报错: %v", sort, err)
		}
	}
	for _, sort := range []int{MaxAnalysisDimSortAbs + 1, -MaxAnalysisDimSortAbs - 1} {
		if err := validateAnalysisDimSort(sort); err == nil || !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("越界 sort %d 应报 ErrInvalidArgument, got %v", sort, err)
		}
	}
}

// TestValidateAnalysisDimOptions 枚举值校验：至少 1 个 / ≤32 个 / value trim 非空 ≤64 /
// 同值重复报错 / 选项 sort 同样受限 / 结果 value 做 trim。
func TestValidateAnalysisDimOptions(t *testing.T) {
	// 正常：trim 生效
	got, err := validateAnalysisDimOptions([]store.DimensionOption{
		{Value: " android ", Sort: 1}, {Value: "iOS", Sort: 2},
	})
	if err != nil {
		t.Fatalf("合法枚举不应报错: %v", err)
	}
	if len(got) != 2 || got[0].Value != "android" || got[1].Value != "iOS" {
		t.Fatalf("枚举 trim 结果异常: %+v", got)
	}

	// 空列表 → 至少 1 个
	if _, err := validateAnalysisDimOptions(nil); err == nil || !errors.Is(err, ErrInvalidArgument) {
		t.Errorf("空枚举应报错, got %v", err)
	}

	// 超 32 个
	many := make([]store.DimensionOption, MaxAnalysisDimOptions+1)
	for i := range many {
		many[i] = store.DimensionOption{Value: "v" + string(rune('a'+i%26)) + string(rune('a'+i/26))}
	}
	if _, err := validateAnalysisDimOptions(many); err == nil || !errors.Is(err, ErrInvalidArgument) {
		t.Errorf("超上限枚举应报错, got %v", err)
	}

	// 空 value / 超长 value
	for _, opts := range [][]store.DimensionOption{
		{{Value: "  "}},                                  // trim 后空
		{{Value: strings.Repeat("v", MaxAnalysisDimOptionLen + 1)}}, // 超长
	} {
		if _, err := validateAnalysisDimOptions(opts); err == nil || !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("非法枚举值 %v 应报 ErrInvalidArgument", opts[0].Value)
		}
	}

	// 同 value 重复
	if _, err := validateAnalysisDimOptions([]store.DimensionOption{
		{Value: "android", Sort: 1}, {Value: "android", Sort: 2},
	}); err == nil || !errors.Is(err, ErrInvalidArgument) {
		t.Errorf("重复枚举值应报错, got %v", err)
	}

	// 选项 sort 越界同样受限
	if _, err := validateAnalysisDimOptions([]store.DimensionOption{
		{Value: "android", Sort: MaxAnalysisDimSortAbs + 1},
	}); err == nil || !errors.Is(err, ErrInvalidArgument) {
		t.Errorf("选项 sort 越界应报错, got %v", err)
	}
}
