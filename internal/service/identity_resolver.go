package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// ErrUnauthenticated 表示保存的凭据引用已失效，调用方应重新认证。
var ErrUnauthenticated = errors.New("身份认证已失效")

// PrincipalRef 是 Run 持久化的无秘密凭据引用；绝不包含 scopes 或身份权限快照。
type PrincipalRef struct {
	UserID    int64  `json:"user_id"`
	Source    string `json:"source"`
	SessionID string `json:"session_id,omitempty"`
	PATID     int64  `json:"pat_id,omitempty"`
}

func validatePrincipalRef(ref PrincipalRef) error {
	if ref.UserID <= 0 {
		return fmt.Errorf("%w: 用户引用无效", ErrUnauthenticated)
	}
	switch ref.Source {
	case SourceWeb:
		if ref.SessionID == "" {
			return fmt.Errorf("%w: Web Session 引用为空", ErrUnauthenticated)
		}
	case SourceAPI:
		if ref.PATID <= 0 {
			return fmt.Errorf("%w: PAT 引用无效", ErrUnauthenticated)
		}
	default:
		return fmt.Errorf("%w: 身份来源无效", ErrUnauthenticated)
	}
	return nil
}

// PrincipalRefFromIdentity 只保留恢复当前身份所需的凭据主键。
func PrincipalRefFromIdentity(actor *Identity) (PrincipalRef, error) {
	if actor == nil {
		return PrincipalRef{}, fmt.Errorf("%w: 身份为空", ErrUnauthenticated)
	}
	ref := PrincipalRef{UserID: actor.UserID, Source: actor.Source}
	switch actor.Source {
	case SourceWeb:
		ref.SessionID = actor.SessionID
	case SourceAPI:
		ref.PATID = actor.PATID
	}
	if err := validatePrincipalRef(ref); err != nil {
		return PrincipalRef{}, err
	}
	return ref, nil
}

// IdentityResolver 按凭据引用恢复身份，每次调用都重新加载当前用户、凭据与权限状态。
type IdentityResolver struct {
	db *gorm.DB
}

func NewIdentityResolver(db *gorm.DB) *IdentityResolver {
	return &IdentityResolver{db: db}
}

func (r *IdentityResolver) Resolve(ctx context.Context, ref PrincipalRef) (*Identity, error) {
	if err := validatePrincipalRef(ref); err != nil {
		return nil, err
	}
	db := r.db.WithContext(ctx)
	var user store.User
	err := db.First(&user, ref.UserID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("%w: 用户不可用", ErrUnauthenticated)
	}
	if err != nil {
		return nil, fmt.Errorf("查询身份用户: %w", err)
	}

	auth := &AuthService{db: db}
	switch ref.Source {
	case SourceWeb:
		var session store.Session
		err := db.Where("id = ? AND user_id = ?", ref.SessionID, ref.UserID).First(&session).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w: Web Session 已撤销", ErrUnauthenticated)
		}
		if err != nil {
			return nil, fmt.Errorf("查询 Web Session: %w", err)
		}
		if !session.ExpiresAt.After(time.Now()) {
			return nil, fmt.Errorf("%w: Web Session 已过期", ErrUnauthenticated)
		}
		identity, err := auth.buildIdentity(&user, SourceWeb, nil)
		if err != nil {
			return nil, err
		}
		identity.SessionID = session.ID
		return identity, nil
	case SourceAPI:
		var pat store.PersonalAccessToken
		err := db.Where("id = ? AND user_id = ?", ref.PATID, ref.UserID).First(&pat).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w: PAT 不属于该用户或已不存在", ErrUnauthenticated)
		}
		if err != nil {
			return nil, fmt.Errorf("查询 PAT: %w", err)
		}
		if pat.RevokedAt != nil {
			return nil, fmt.Errorf("%w: PAT 已撤销", ErrUnauthenticated)
		}
		identity, err := auth.buildIdentity(&user, SourceAPI, append([]string(nil), pat.Scopes...))
		if err != nil {
			return nil, err
		}
		identity.PATID = pat.ID
		return identity, nil
	default:
		return nil, fmt.Errorf("%w: 身份来源无效", ErrUnauthenticated)
	}
}
