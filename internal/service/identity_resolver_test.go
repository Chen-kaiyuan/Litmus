package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

type identityResolverFixture struct {
	db      *gorm.DB
	auth    *AuthService
	user    *store.User
	webRaw  string
	session store.Session
	pat     *store.PersonalAccessToken
	token   string
}

func newIdentityResolverFixture(t *testing.T) *identityResolverFixture {
	t.Helper()
	db := newTestDB(t)
	roleName := "研发"
	if err := EnsureJobRole(db, roleName); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&store.JobRole{}).Where("name = ?", roleName).
		Update("permissions", store.PermList{"cases:write"}).Error; err != nil {
		t.Fatal(err)
	}
	auth := New(db)
	hash, err := HashPassword("pass-123456")
	if err != nil {
		t.Fatal(err)
	}
	user := store.User{Username: "resolver", PasswordHash: hash, DisplayName: "Resolver", JobRole: &roleName}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	webRaw := strings.Repeat("w", 64)
	session := store.Session{ID: sha256Hex(webRaw), UserID: user.ID, ExpiresAt: time.Now().Add(time.Hour)}
	if err := db.Create(&session).Error; err != nil {
		t.Fatal(err)
	}
	pat, token, err := auth.CreatePAT(user.ID, "resolver-token", []string{"cases:write", "projects:read"})
	if err != nil {
		t.Fatal(err)
	}
	return &identityResolverFixture{db: db, auth: auth, user: &user, webRaw: webRaw, session: session, pat: pat, token: token}
}

func (f *identityResolverFixture) webRef() PrincipalRef {
	return PrincipalRef{UserID: f.user.ID, Source: SourceWeb, SessionID: f.session.ID}
}

func (f *identityResolverFixture) apiRef() PrincipalRef {
	return PrincipalRef{UserID: f.user.ID, Source: SourceAPI, PATID: f.pat.ID}
}

func TestIdentityResolverPrincipalRefFromResolvedIdentities(t *testing.T) {
	f := newIdentityResolverFixture(t)
	web, err := f.auth.ResolveSession(f.webRaw)
	if err != nil || web == nil {
		t.Fatalf("ResolveWeb = (%+v, %v)", web, err)
	}
	webRef, err := PrincipalRefFromIdentity(web)
	if err != nil {
		t.Fatal(err)
	}
	if webRef != f.webRef() {
		t.Fatalf("Web PrincipalRef=%+v, want %+v", webRef, f.webRef())
	}
	api, err := f.auth.ResolvePAT(f.token)
	if err != nil || api == nil {
		t.Fatalf("ResolvePAT = (%+v, %v)", api, err)
	}
	apiRef, err := PrincipalRefFromIdentity(api)
	if err != nil {
		t.Fatal(err)
	}
	if apiRef != f.apiRef() {
		t.Fatalf("API PrincipalRef=%+v, want %+v", apiRef, f.apiRef())
	}

	api.Scopes = []string{"*"}
	api.JobRolePermissions = []string{"*"}
	canonical, err := json.Marshal(apiRef)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`{"user_id":%d,"source":"api","pat_id":%d}`, f.user.ID, f.pat.ID)
	if string(canonical) != want {
		t.Fatalf("PrincipalRef JSON=%s, want %s", canonical, want)
	}
	for _, forbidden := range []string{f.token, f.pat.TokenHash, "scope", "permission", "cookie", "api_key", "token"} {
		if strings.Contains(string(canonical), forbidden) {
			t.Fatalf("PrincipalRef 泄露 %q: %s", forbidden, canonical)
		}
	}
	if _, err := PrincipalRefFromIdentity(nil); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("nil identity err=%v, want ErrUnauthenticated", err)
	}
}

func TestIdentityResolverResolveReloadsCurrentAPIIdentity(t *testing.T) {
	f := newIdentityResolverFixture(t)
	if err := f.db.Model(&store.PersonalAccessToken{}).Where("id = ?", f.pat.ID).
		Update("scopes", store.ScopeList{"cases:read"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Model(&store.JobRole{}).Where("name = ?", *f.user.JobRole).
		Update("permissions", store.PermList{"cases:read"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Model(&store.User{}).Where("id = ?", f.user.ID).Update("display_name", "当前用户名").Error; err != nil {
		t.Fatal(err)
	}
	resolved, err := NewIdentityResolver(f.db).Resolve(context.Background(), f.apiRef())
	if err != nil {
		t.Fatal(err)
	}
	if resolved.PATID != f.pat.ID || resolved.SessionID != "" || resolved.DisplayName != "当前用户名" {
		t.Fatalf("API 身份引用异常: %+v", resolved)
	}
	if !reflect.DeepEqual(resolved.Scopes, []string{"cases:read"}) || !reflect.DeepEqual(resolved.JobRolePermissions, []string{"cases:read"}) {
		t.Fatalf("未重新加载当前 scopes/身份权限: %+v", resolved)
	}
	if identityAllows(resolved, ResCases, ScopeWrite) {
		t.Fatal("旧身份写权限不得沿用")
	}
}

func TestIdentityResolverResolveReloadsCurrentWebIdentity(t *testing.T) {
	f := newIdentityResolverFixture(t)
	if err := f.db.Model(&store.JobRole{}).Where("name = ?", *f.user.JobRole).
		Update("permissions", store.PermList{"cases:read"}).Error; err != nil {
		t.Fatal(err)
	}
	stale := &Identity{UserID: f.user.ID, Source: SourceWeb, SessionID: f.session.ID, Scopes: []string{"*"}, JobRolePermissions: []string{"*"}}
	ref, err := PrincipalRefFromIdentity(stale)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := NewIdentityResolver(f.db).Resolve(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.SessionID != f.session.ID || resolved.PATID != 0 || len(resolved.Scopes) != 0 {
		t.Fatalf("Web 身份不应携带 PAT scopes: %+v", resolved)
	}
	if !reflect.DeepEqual(resolved.JobRolePermissions, []string{"cases:read"}) || identityAllows(resolved, ResCases, ScopeWrite) {
		t.Fatalf("Web 身份未使用当前身份权限: %+v", resolved)
	}
}

func TestIdentityResolverRejectsInvalidCredentialStates(t *testing.T) {
	tests := []struct {
		name  string
		ref   func(*identityResolverFixture) PrincipalRef
		block func(*testing.T, *identityResolverFixture)
	}{
		{
			name: "用户停用或删除后不可用",
			ref:  (*identityResolverFixture).webRef,
			block: func(t *testing.T, f *identityResolverFixture) {
				// V1 用户表没有独立 disabled 字段；删除用户是现有模型中的用户失效路径。
				if err := f.db.Where("user_id = ?", f.user.ID).Delete(&store.Session{}).Error; err != nil {
					t.Fatal(err)
				}
				if err := f.db.Where("user_id = ?", f.user.ID).Delete(&store.PersonalAccessToken{}).Error; err != nil {
					t.Fatal(err)
				}
				if err := f.db.Where("id = ?", f.user.ID).Delete(&store.User{}).Error; err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "Web Session 撤销",
			ref:  (*identityResolverFixture).webRef,
			block: func(t *testing.T, f *identityResolverFixture) {
				if err := f.db.Where("id = ?", f.session.ID).Delete(&store.Session{}).Error; err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "Web Session 过期",
			ref:  (*identityResolverFixture).webRef,
			block: func(t *testing.T, f *identityResolverFixture) {
				if err := f.db.Model(&store.Session{}).Where("id = ?", f.session.ID).
					Update("expires_at", time.Now().Add(-time.Minute)).Error; err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "PAT 撤销",
			ref:  (*identityResolverFixture).apiRef,
			block: func(t *testing.T, f *identityResolverFixture) {
				if err := f.auth.RevokePAT(f.user.ID, f.pat.ID); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "PATID 与 UserID 不匹配",
			ref:  (*identityResolverFixture).apiRef,
			block: func(t *testing.T, f *identityResolverFixture) {
				hash, err := HashPassword("pass-123456")
				if err != nil {
					t.Fatal(err)
				}
				other := store.User{Username: "other-resolver", PasswordHash: hash, DisplayName: "Other"}
				if err := f.db.Create(&other).Error; err != nil {
					t.Fatal(err)
				}
				otherPAT, _, err := f.auth.CreatePAT(other.ID, "other-token", []string{"cases:write"})
				if err != nil {
					t.Fatal(err)
				}
				f.pat = otherPAT
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newIdentityResolverFixture(t)
			tc.block(t, f)
			ref := tc.ref(f)
			resolved, err := NewIdentityResolver(f.db).Resolve(context.Background(), ref)
			if resolved != nil || !errors.Is(err, ErrUnauthenticated) {
				t.Fatalf("Resolve = (%+v, %v), want (nil, ErrUnauthenticated)", resolved, err)
			}
		})
	}
}
