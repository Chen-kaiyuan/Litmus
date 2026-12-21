package service

import (
	"path/filepath"
	"testing"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// newTestDB 建临时 SQLite 库并完成迁移。
func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := store.Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "test.db")})
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	if err := store.Migrate(db); err != nil {
		t.Fatalf("执行迁移失败: %v", err)
	}
	return db
}

func TestPasswordHash(t *testing.T) {
	hash, err := HashPassword("s3cret!")
	if err != nil {
		t.Fatalf("生成哈希失败: %v", err)
	}
	if hash == "s3cret!" || len(hash) < 20 {
		t.Fatalf("哈希应为 bcrypt 密文，实际 %q", hash)
	}
	if !CheckPassword(hash, "s3cret!") {
		t.Error("正确密码校验应通过")
	}
	if CheckPassword(hash, "wrong") {
		t.Error("错误密码校验应失败")
	}
	if CheckPassword("not-a-bcrypt-hash", "s3cret!") {
		t.Error("非法哈希应校验失败而非报错")
	}
}

func TestEnsureAdmin(t *testing.T) {
	db := newTestDB(t)

	if err := EnsureAdmin(db, "admin", "pass-123456"); err != nil {
		t.Fatalf("创建初始管理员失败: %v", err)
	}
	// 再次启动：已有用户则跳过，不重复创建
	if err := EnsureAdmin(db, "admin", "pass-123456"); err != nil {
		t.Fatalf("重复执行应幂等: %v", err)
	}

	var users []store.User
	if err := db.Find(&users).Error; err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	if len(users) != 1 {
		t.Fatalf("用户数 = %d, 期望 1", len(users))
	}
	u := users[0]
	if u.Username != "admin" || !u.IsAdmin || u.PasswordHash == "" {
		t.Fatalf("管理员字段异常: %+v", u)
	}
	if !CheckPassword(u.PasswordHash, "pass-123456") {
		t.Error("管理员密码应可用配置的明文校验通过")
	}
	if u.ID == 0 {
		t.Error("用户 ID 应由应用层生成（非零）")
	}
}

func TestScopeCheck(t *testing.T) {
	cases := []struct {
		scopes   []string
		resource string
		action   string
		want     bool
	}{
		{nil, "cases", "write", true},             // 空 scope 默认全开
		{[]string{}, "cases", "delete", true},     // 空集合默认全开
		{[]string{"*"}, "cases", "read", true},    // 显式全开
		{[]string{"cases:read"}, "cases", "read", true},
		{[]string{"cases:read"}, "cases", "write", false},
		{[]string{"cases:write"}, "cases", "delete", false}, // delete 单独一档
		{[]string{"cases:read"}, "defects", "read", false},
		{[]string{"cases:read", "defects:write"}, "defects", "write", true},
	}
	for _, c := range cases {
		if got := CheckScope(c.scopes, c.resource, c.action); got != c.want {
			t.Errorf("CheckScope(%v, %s, %s) = %v, 期望 %v", c.scopes, c.resource, c.action, got, c.want)
		}
	}

	for _, s := range []string{"cases:read", "defects:delete", "*", "plans:write", "envs:delete"} {
		if !ValidScope(s) {
			t.Errorf("scope %q 应合法", s)
		}
	}
	for _, s := range []string{"cases:view", "case:read", "cases", "cases:readx", "*:read", ""} {
		if ValidScope(s) {
			t.Errorf("scope %q 应非法", s)
		}
	}
}

func TestNewIDUniqueAndOrdered(t *testing.T) {
	const n = 10000
	seen := make(map[int64]struct{}, n)
	var prev int64
	for i := 0; i < n; i++ {
		id := store.NewID()
		if _, dup := seen[id]; dup {
			t.Fatalf("ID %d 重复", id)
		}
		seen[id] = struct{}{}
		if id <= prev && i > 0 {
			t.Fatalf("ID 应大致单调递增: prev=%d cur=%d", prev, id)
		}
		prev = id
	}
}

func TestResolvePATPopulatesPATID(t *testing.T) {
	f := newIdentityResolverFixture(t)
	identity, err := f.auth.ResolvePAT(f.token)
	if err != nil || identity == nil {
		t.Fatalf("ResolvePAT = (%+v, %v)", identity, err)
	}
	if identity.PATID != f.pat.ID || identity.Source != SourceAPI {
		t.Fatalf("PAT 身份未保留当前凭据引用: %+v", identity)
	}
	ref, err := PrincipalRefFromIdentity(identity)
	if err != nil {
		t.Fatal(err)
	}
	if ref.PATID != f.pat.ID || ref.UserID != f.user.ID || ref.SessionID != "" {
		t.Fatalf("PAT PrincipalRef 异常: %+v", ref)
	}
}
