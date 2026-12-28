package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
	"gorm.io/gorm"
)

const vaultMaskedValue = "••••••••"

var vaultHeaderNamePattern = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

type VaultService struct {
	db  *gorm.DB
	key []byte
}

func NewVaultService(db *gorm.DB, key []byte) *VaultService { return &VaultService{db: db, key: key} }

type CreateVaultSecretInput struct {
	ProjectID            int64    `json:"project_id"`
	Name                 string   `json:"name"`
	Type                 string   `json:"type"`
	HeaderName           string   `json:"header_name"`
	Scope                string   `json:"scope"`
	Description          string   `json:"description"`
	AllowedPatterns      []string `json:"allowed_patterns"`
	Plaintext            string   `json:"plaintext"`
	RotationIntervalDays *int     `json:"rotation_interval_days"`
}

type UpdateVaultSecretInput struct {
	Name                 *string   `json:"name"`
	Scope                *string   `json:"scope"`
	Description          *string   `json:"description"`
	AllowedPatterns      *[]string `json:"allowed_patterns"`
	RotationIntervalDays *int      `json:"rotation_interval_days"`
}

type VaultSecretView struct {
	ID                   int64      `json:"id"`
	ProjectID            int64      `json:"project_id"`
	Name                 string     `json:"name"`
	Type                 string     `json:"type"`
	HeaderName           string     `json:"header_name"`
	Scope                string     `json:"scope"`
	Description          string     `json:"description"`
	AllowedPatterns      []string   `json:"target_url_patterns"`
	MaskedValue          string     `json:"masked_value"`
	Version              int        `json:"version"`
	Status               string     `json:"status"`
	RotationIntervalDays int        `json:"rotation_interval_days"`
	NextRotationAt       *time.Time `json:"next_rotation_at"`
	RotationDue          bool       `json:"rotation_due"`
	CreatedBy            int64      `json:"created_by"`
	LastRotatedAt        *time.Time `json:"last_rotated_at"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

type VaultInjectionView struct {
	SecretID   int64  `json:"secret_id"`
	Version    int    `json:"version"`
	Allowed    bool   `json:"allowed"`
	HeaderName string `json:"header_name"`
}

type SecurityAuditFilter struct {
	ResourceType string `json:"resource_type"`
	ResourceID   int64  `json:"resource_id"`
	Action       string `json:"action"`
	Limit        int    `json:"limit"`
}

func (s *VaultService) CreateSecret(actor *Identity, in CreateVaultSecretInput) (*VaultSecretView, error) {
	if err := authorizeProjectResource(s.db, actor, in.ProjectID, ResEnvs, ScopeWrite); err != nil {
		return nil, err
	}
	if err := s.ensureAvailable(); err != nil {
		return nil, err
	}
	if in.Type == "" {
		in.Type = "bearer"
	}
	if in.Scope == "" {
		in.Scope = "private"
	}
	if in.HeaderName == "" {
		in.HeaderName = "Authorization"
	}
	patterns, err := validateVaultSecretInput(in.Name, in.Type, in.HeaderName, in.Scope, in.AllowedPatterns, in.Plaintext)
	if err != nil {
		return nil, err
	}
	ciphertext, err := store.Encrypt(s.key, []byte(in.Plaintext))
	if err != nil {
		return nil, fmt.Errorf("encrypt vault secret: %w", err)
	}
	if in.HeaderName == "" {
		in.HeaderName = "Authorization"
	}
	rotationDays := 90
	if in.RotationIntervalDays != nil {
		rotationDays = *in.RotationIntervalDays
	}
	if rotationDays < 0 || rotationDays > 3650 {
		return nil, fmt.Errorf("%w: rotation interval out of range", ErrInvalidArgument)
	}
	now := time.Now()
	secret := store.VaultSecret{ProjectID: in.ProjectID, Name: strings.TrimSpace(in.Name), Type: in.Type, HeaderName: in.HeaderName, Scope: in.Scope, Description: in.Description, AllowedPatternsJSON: string(vaultJSON(patterns)), Ciphertext: ciphertext, Version: 1, Status: "active", RotationIntervalDays: rotationDays, CreatedBy: actor.UserID, LastRotatedAt: &now}
	if err := s.db.Create(&secret).Error; err != nil {
		return nil, err
	}
	if err := s.audit(actor, secret.ProjectID, "vault.created", "vault_secret", secret.ID, "", map[string]any{"scope": secret.Scope, "version": secret.Version}); err != nil {
		return nil, err
	}
	return vaultSecretView(secret), nil
}

func (s *VaultService) ListSecrets(actor *Identity, projectID int64) ([]VaultSecretView, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResEnvs, ScopeRead); err != nil {
		return nil, err
	}
	var rows []store.VaultSecret
	if err := s.db.Where("project_id = ?", projectID).Order("created_at DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	views := make([]VaultSecretView, 0, len(rows))
	for _, row := range rows {
		allowed, err := s.canAccess(actor, &row)
		if err != nil {
			return nil, err
		}
		if allowed {
			views = append(views, *vaultSecretView(row))
		}
	}
	return views, nil
}

func (s *VaultService) GetSecret(actor *Identity, id int64) (*VaultSecretView, error) {
	secret, err := s.loadSecret(actor, id, ScopeRead)
	if err != nil {
		return nil, err
	}
	if err := s.audit(actor, secret.ProjectID, "vault.accessed", "vault_secret", secret.ID, "", map[string]any{"version": secret.Version}); err != nil {
		return nil, err
	}
	return vaultSecretView(*secret), nil
}

func (s *VaultService) UpdateSecret(actor *Identity, id int64, in UpdateVaultSecretInput) (*VaultSecretView, error) {
	secret, err := s.loadSecret(actor, id, ScopeWrite)
	if err != nil {
		return nil, err
	}
	if secret.CreatedBy != actor.UserID {
		return nil, ErrForbidden
	}
	updates := map[string]any{"updated_at": time.Now()}
	if in.Name != nil {
		if strings.TrimSpace(*in.Name) == "" {
			return nil, fmt.Errorf("%w: name required", ErrInvalidArgument)
		}
		updates["name"] = strings.TrimSpace(*in.Name)
	}
	if in.Scope != nil {
		if *in.Scope != "private" && *in.Scope != "shared" {
			return nil, fmt.Errorf("%w: invalid scope", ErrInvalidArgument)
		}
		updates["scope"] = *in.Scope
	}
	if in.AllowedPatterns != nil {
		patterns, err := validateVaultPatterns(*in.AllowedPatterns)
		if err != nil {
			return nil, err
		}
		updates["allowed_patterns_json"] = string(vaultJSON(patterns))
	}
	if in.Description != nil {
		updates["description"] = *in.Description
	}
	if in.RotationIntervalDays != nil {
		if *in.RotationIntervalDays < 0 || *in.RotationIntervalDays > 3650 {
			return nil, fmt.Errorf("%w: rotation interval out of range", ErrInvalidArgument)
		}
		updates["rotation_interval_days"] = *in.RotationIntervalDays
	}
	if err := s.db.Model(&store.VaultSecret{}).Where("id = ?", id).Updates(updates).Error; err != nil {
		return nil, err
	}
	if err := s.audit(actor, secret.ProjectID, "vault.updated", "vault_secret", id, "", map[string]any{"fields": vaultUpdateFields(in)}); err != nil {
		return nil, err
	}
	return s.GetSecret(actor, id)
}

func (s *VaultService) RotateSecret(actor *Identity, id int64, plaintext string) (*VaultSecretView, error) {
	secret, err := s.loadSecret(actor, id, ScopeWrite)
	if err != nil {
		return nil, err
	}
	if secret.CreatedBy != actor.UserID {
		return nil, ErrForbidden
	}
	if err := s.ensureAvailable(); err != nil {
		return nil, err
	}
	if plaintext == "" {
		return nil, fmt.Errorf("%w: plaintext required", ErrInvalidArgument)
	}
	ciphertext, err := store.Encrypt(s.key, []byte(plaintext))
	if err != nil {
		return nil, fmt.Errorf("encrypt vault secret: %w", err)
	}
	now := time.Now()
	if err := s.db.Model(&store.VaultSecret{}).Where("id = ?", id).Updates(map[string]any{"ciphertext": ciphertext, "version": secret.Version + 1, "status": "active", "last_rotated_at": now, "updated_at": now}).Error; err != nil {
		return nil, err
	}
	if err := s.audit(actor, secret.ProjectID, "vault.rotated", "vault_secret", id, "", map[string]any{"version": secret.Version + 1}); err != nil {
		return nil, err
	}
	return s.GetSecret(actor, id)
}

func (s *VaultService) DeleteSecret(actor *Identity, id int64) error {
	secret, err := s.loadSecret(actor, id, ScopeWrite)
	if err != nil {
		return err
	}
	if secret.CreatedBy != actor.UserID {
		return ErrForbidden
	}
	if err := s.db.Where("id = ?", id).Delete(&store.VaultSecretGrant{}).Error; err != nil {
		return err
	}
	if err := s.db.Delete(&store.VaultSecret{}, id).Error; err != nil {
		return err
	}
	return s.audit(actor, secret.ProjectID, "vault.deleted", "vault_secret", id, "", map[string]any{})
}

func (s *VaultService) GrantSecret(actor *Identity, id, userID int64) error {
	secret, err := s.loadSecret(actor, id, ScopeWrite)
	if err != nil {
		return err
	}
	if secret.CreatedBy != actor.UserID || secret.Scope != "shared" {
		return ErrForbidden
	}
	if userID == 0 {
		return fmt.Errorf("%w: user_id required", ErrInvalidArgument)
	}
	var count int64
	if err := s.db.Model(&store.User{}).Where("id = ?", userID).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return ErrNotFound
	}
	grant := store.VaultSecretGrant{SecretID: id, UserID: userID, CreatedBy: actor.UserID}
	if err := s.db.Where("secret_id = ? AND user_id = ?", id, userID).FirstOrCreate(&grant).Error; err != nil {
		return err
	}
	return s.audit(actor, secret.ProjectID, "vault.granted", "vault_secret", id, "", map[string]any{"user_id": userID})
}

func (s *VaultService) RevokeSecret(actor *Identity, id, userID int64) error {
	secret, err := s.loadSecret(actor, id, ScopeWrite)
	if err != nil {
		return err
	}
	if secret.CreatedBy != actor.UserID {
		return ErrForbidden
	}
	if err := s.db.Where("secret_id = ? AND user_id = ?", id, userID).Delete(&store.VaultSecretGrant{}).Error; err != nil {
		return err
	}
	return s.audit(actor, secret.ProjectID, "vault.revoked", "vault_secret", id, "", map[string]any{"user_id": userID})
}

func (s *VaultService) ListGrants(actor *Identity, id int64) ([]store.VaultSecretGrant, error) {
	secret, err := s.loadSecret(actor, id, ScopeRead)
	if err != nil {
		return nil, err
	}
	if secret.CreatedBy != actor.UserID {
		return nil, ErrForbidden
	}
	var grants []store.VaultSecretGrant
	return grants, s.db.Where("secret_id = ?", id).Order("created_at").Find(&grants).Error
}

// InjectIntoRequest decrypts only into a server-side outbound request after permission and URL checks.
// It deliberately returns metadata only; there is no HTTP endpoint that returns plaintext.
func (s *VaultService) InjectIntoRequest(actor *Identity, id int64, request *http.Request) (*VaultInjectionView, error) {
	if request == nil || request.URL == nil {
		return nil, fmt.Errorf("%w: outbound request required", ErrInvalidArgument)
	}
	secret, err := s.loadSecret(actor, id, ScopeRead)
	if err != nil {
		return nil, err
	}
	if err := s.ensureAvailable(); err != nil {
		return nil, err
	}
	host := request.URL.Host
	if !vaultURLMatches(secret.AllowedPatternsJSON, request.URL) {
		if auditErr := s.audit(actor, secret.ProjectID, "vault.injection_denied", "vault_secret", id, host, map[string]any{"version": secret.Version}); auditErr != nil {
			return nil, auditErr
		}
		return &VaultInjectionView{SecretID: id, Version: secret.Version, Allowed: false, HeaderName: secret.HeaderName}, ErrForbidden
	}
	plaintext, err := store.Decrypt(s.key, secret.Ciphertext)
	if err != nil {
		return nil, fmt.Errorf("decrypt vault secret: %w", err)
	}
	value := string(plaintext)
	if secret.Type == "bearer" {
		value = "Bearer " + value
	}
	request.Header.Set(secret.HeaderName, value)
	view := &VaultInjectionView{SecretID: id, Version: secret.Version, Allowed: true, HeaderName: secret.HeaderName}
	if err := s.audit(actor, secret.ProjectID, "vault.injected", "vault_secret", id, host, map[string]any{"version": secret.Version, "header_name": secret.HeaderName}); err != nil {
		request.Header.Del(secret.HeaderName)
		return nil, err
	}
	return view, nil
}

func (s *VaultService) ListAudit(actor *Identity, projectID int64, filter SecurityAuditFilter) ([]store.SecurityAuditLog, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResEnvs, ScopeRead); err != nil {
		return nil, err
	}
	query := s.db.Where("project_id = ?", projectID).Order("created_at DESC, id DESC")
	if filter.ResourceType != "" {
		query = query.Where("resource_type = ?", filter.ResourceType)
	}
	if filter.ResourceID != 0 {
		query = query.Where("resource_id = ?", filter.ResourceID)
	}
	if filter.Action != "" {
		query = query.Where("action = ?", filter.Action)
	}
	if filter.Limit <= 0 || filter.Limit > 200 {
		filter.Limit = 100
	}
	var rows []store.SecurityAuditLog
	return rows, query.Limit(filter.Limit).Find(&rows).Error
}

func (s *VaultService) loadSecret(actor *Identity, id int64, action string) (*store.VaultSecret, error) {
	var secret store.VaultSecret
	if err := s.db.First(&secret, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if err := authorizeProjectResource(s.db, actor, secret.ProjectID, ResEnvs, action); err != nil {
		return nil, err
	}
	allowed, err := s.canAccess(actor, &secret)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, ErrForbidden
	}
	return &secret, nil
}

func (s *VaultService) canAccess(actor *Identity, secret *store.VaultSecret) (bool, error) {
	if actor == nil {
		return false, nil
	}
	if secret.CreatedBy == actor.UserID {
		return true, nil
	}
	if secret.Scope != "shared" {
		return false, nil
	}
	var count int64
	err := s.db.Model(&store.VaultSecretGrant{}).Where("secret_id = ? AND user_id = ?", secret.ID, actor.UserID).Count(&count).Error
	return count > 0, err
}

func (s *VaultService) audit(actor *Identity, projectID int64, action, resourceType string, resourceID int64, host string, details map[string]any) error {
	var actorID *int64
	if actor != nil {
		actorID = &actor.UserID
	}
	var id *int64
	if resourceID != 0 {
		id = &resourceID
	}
	if hostURL, err := url.Parse("//" + host); err == nil && hostURL.Hostname() != "" {
		host = hostURL.Host
	}
	// details is constructed by callers from non-sensitive primitives only.
	return s.db.Create(&store.SecurityAuditLog{ProjectID: projectID, ActorUserID: actorID, Action: action, ResourceType: resourceType, ResourceID: id, TargetHost: host, RequestID: fmt.Sprintf("audit-%d", store.NewID()), DetailsJSON: string(vaultJSON(details))}).Error
}

func (s *VaultService) ensureAvailable() error {
	if len(s.key) != 32 {
		return fmt.Errorf("%w: vault encryption key unavailable", ErrUnavailable)
	}
	return nil
}

func vaultSecretView(secret store.VaultSecret) *VaultSecretView {
	var patterns []string
	_ = json.Unmarshal([]byte(secret.AllowedPatternsJSON), &patterns)
	view := &VaultSecretView{ID: secret.ID, ProjectID: secret.ProjectID, Name: secret.Name, Type: secret.Type, HeaderName: secret.HeaderName, Scope: secret.Scope, Description: secret.Description, AllowedPatterns: patterns, MaskedValue: vaultMaskedValue, Version: secret.Version, Status: secret.Status, RotationIntervalDays: secret.RotationIntervalDays, CreatedBy: secret.CreatedBy, LastRotatedAt: secret.LastRotatedAt, CreatedAt: secret.CreatedAt, UpdatedAt: secret.UpdatedAt}
	if secret.LastRotatedAt != nil && secret.RotationIntervalDays > 0 {
		next := secret.LastRotatedAt.Add(time.Duration(secret.RotationIntervalDays) * 24 * time.Hour)
		view.NextRotationAt = &next
		view.RotationDue = !time.Now().Before(next)
	}
	return view
}

func validateVaultSecretInput(name, kind, headerName, scope string, patterns []string, plaintext string) ([]string, error) {
	if strings.TrimSpace(name) == "" || plaintext == "" {
		return nil, fmt.Errorf("%w: name and plaintext required", ErrInvalidArgument)
	}
	if kind == "" {
		kind = "bearer"
	}
	if kind != "bearer" && kind != "header" && kind != "api_key" && kind != "basic" {
		return nil, fmt.Errorf("%w: invalid secret type", ErrInvalidArgument)
	}
	if scope == "" {
		scope = "private"
	}
	if scope != "private" && scope != "shared" {
		return nil, fmt.Errorf("%w: invalid scope", ErrInvalidArgument)
	}
	if headerName == "" {
		headerName = "Authorization"
	}
	if !vaultHeaderNamePattern.MatchString(headerName) {
		return nil, fmt.Errorf("%w: invalid header name", ErrInvalidArgument)
	}
	return validateVaultPatterns(patterns)
}

func validateVaultPatterns(patterns []string) ([]string, error) {
	if len(patterns) == 0 || len(patterns) > 50 {
		return nil, fmt.Errorf("%w: 1..50 URL patterns required", ErrInvalidArgument)
	}
	result := make([]string, 0, len(patterns))
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		parsed, err := url.Parse(pattern)
		if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (strings.Contains(parsed.Host, "*") && !strings.HasPrefix(parsed.Hostname(), "*.")) || (strings.Contains(parsed.Path, "*") && !strings.HasSuffix(parsed.Path, "*")) {
			return nil, fmt.Errorf("%w: invalid URL whitelist pattern", ErrInvalidArgument)
		}
		result = append(result, pattern)
	}
	return result, nil
}

func vaultURLMatches(rawPatterns string, target *url.URL) bool {
	if target == nil || target.User != nil || (target.Scheme != "https" && target.Scheme != "http") {
		return false
	}
	var patterns []string
	if json.Unmarshal([]byte(rawPatterns), &patterns) != nil {
		return false
	}
	for _, pattern := range patterns {
		allowed, err := url.Parse(pattern)
		if err != nil || allowed.Scheme != target.Scheme || vaultEffectivePort(allowed) != vaultEffectivePort(target) {
			continue
		}
		allowedHost, targetHost := strings.ToLower(allowed.Hostname()), strings.ToLower(target.Hostname())
		hostMatches := allowedHost == targetHost
		if strings.HasPrefix(allowedHost, "*.") {
			suffix := strings.TrimPrefix(allowedHost, "*")
			hostMatches = strings.HasSuffix(targetHost, suffix) && targetHost != strings.TrimPrefix(allowedHost, "*.")
		}
		if !hostMatches {
			continue
		}
		allowedPath := allowed.EscapedPath()
		pathMatches := allowedPath == target.EscapedPath()
		if strings.HasSuffix(allowedPath, "*") {
			pathMatches = strings.HasPrefix(target.EscapedPath(), strings.TrimSuffix(allowedPath, "*"))
		}
		if pathMatches {
			return true
		}
	}
	return false
}

func vaultEffectivePort(value *url.URL) string {
	if value.Port() != "" {
		return value.Port()
	}
	if value.Scheme == "https" {
		return "443"
	}
	return "80"
}

func vaultUpdateFields(in UpdateVaultSecretInput) []string {
	fields := []string{}
	if in.Name != nil {
		fields = append(fields, "name")
	}
	if in.Scope != nil {
		fields = append(fields, "scope")
	}
	if in.AllowedPatterns != nil {
		fields = append(fields, "allowed_patterns")
	}
	if in.Description != nil {
		fields = append(fields, "description")
	}
	if in.RotationIntervalDays != nil {
		fields = append(fields, "rotation_interval_days")
	}
	return fields
}

func vaultJSON(value any) []byte { data, _ := json.Marshal(value); return data }
