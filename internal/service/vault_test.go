package service

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

const vaultTestPlaintext = "vault-test-secret-never-log-this"

func TestVaultRotationExpiry(t *testing.T) {
	svc, project := newVaultFixture(t)
	created := createVaultSecret(t, svc, project.ID, "private")
	if created.RotationIntervalDays != 90 || created.NextRotationAt == nil || created.RotationDue {
		t.Fatalf("default rotation=%+v", created)
	}
	description := "rotate quarterly"
	days := 1
	updated, err := svc.UpdateSecret(agentAdminIdentity(), created.ID, UpdateVaultSecretInput{Description: &description, RotationIntervalDays: &days})
	if err != nil || updated.Description != description || updated.RotationIntervalDays != 1 {
		t.Fatalf("updated=%+v err=%v", updated, err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := svc.db.Model(&store.VaultSecret{}).Where("id = ?", created.ID).Update("last_rotated_at", old).Error; err != nil {
		t.Fatal(err)
	}
	due, err := svc.GetSecret(agentAdminIdentity(), created.ID)
	if err != nil || !due.RotationDue {
		t.Fatalf("due=%+v err=%v", due, err)
	}
	rotated, err := svc.RotateSecret(agentAdminIdentity(), created.ID, "rotation-expiry-new-secret")
	if err != nil || rotated.RotationDue {
		t.Fatalf("rotated=%+v err=%v", rotated, err)
	}
}

func newVaultFixture(t *testing.T) (*VaultService, *store.Project) {
	t.Helper()
	agents, project, _ := newAgentServiceFixture(t)
	return NewVaultService(agents.db, make([]byte, 32)), project
}

func createVaultSecret(t *testing.T, svc *VaultService, projectID int64, scope string) *VaultSecretView {
	t.Helper()
	secret, err := svc.CreateSecret(agentAdminIdentity(), CreateVaultSecretInput{ProjectID: projectID, Name: "api-token", Type: "bearer", Scope: scope, AllowedPatterns: []string{"https://api.example.com/v1/*"}, Plaintext: vaultTestPlaintext})
	if err != nil {
		t.Fatal(err)
	}
	return secret
}

func TestVaultEncryptionRotationInjectionAndAudit(t *testing.T) {
	svc, project := newVaultFixture(t)
	created := createVaultSecret(t, svc, project.ID, "private")
	if created.MaskedValue == "" || created.Version != 1 || created.Status != "active" {
		t.Fatalf("created=%+v", created)
	}
	serialized, _ := json.Marshal(created)
	if strings.Contains(string(serialized), vaultTestPlaintext) {
		t.Fatal("metadata response leaked plaintext")
	}
	var raw store.VaultSecret
	if err := svc.db.First(&raw, created.ID).Error; err != nil {
		t.Fatal(err)
	}
	if raw.Ciphertext == "" || strings.Contains(raw.Ciphertext, vaultTestPlaintext) {
		t.Fatal("plaintext was stored")
	}
	decrypted, err := store.Decrypt(make([]byte, 32), raw.Ciphertext)
	if err != nil || string(decrypted) != vaultTestPlaintext {
		t.Fatalf("decrypt=%q err=%v", decrypted, err)
	}

	request := httptest.NewRequest("GET", "https://api.example.com/v1/models?key=must-not-be-logged", nil)
	injected, err := svc.InjectIntoRequest(agentAdminIdentity(), created.ID, request)
	if err != nil || !injected.Allowed || injected.Version != 1 {
		t.Fatalf("injected=%+v err=%v", injected, err)
	}
	if request.Header.Get("Authorization") != "Bearer "+vaultTestPlaintext {
		t.Fatal("secret was not injected into the outbound request")
	}
	injectedJSON, _ := json.Marshal(injected)
	if strings.Contains(string(injectedJSON), vaultTestPlaintext) {
		t.Fatal("injection metadata leaked secret")
	}

	deniedRequest := httptest.NewRequest("GET", "https://evil.example.net/v1/models", nil)
	if _, err := svc.InjectIntoRequest(agentAdminIdentity(), created.ID, deniedRequest); !errors.Is(err, ErrForbidden) {
		t.Fatalf("denied err=%v", err)
	}
	if deniedRequest.Header.Get("Authorization") != "" {
		t.Fatal("denied URL received secret")
	}
	rotated, err := svc.RotateSecret(agentAdminIdentity(), created.ID, "rotated-secret")
	if err != nil || rotated.Version != 2 {
		t.Fatalf("rotated=%+v err=%v", rotated, err)
	}
	next := httptest.NewRequest("GET", "https://api.example.com/v1/next", nil)
	injected, err = svc.InjectIntoRequest(agentAdminIdentity(), created.ID, next)
	if err != nil || injected.Version != 2 || next.Header.Get("Authorization") != "Bearer rotated-secret" {
		t.Fatalf("next injection header=%q meta=%+v err=%v", next.Header.Get("Authorization"), injected, err)
	}

	audits, err := svc.ListAudit(agentAdminIdentity(), project.ID, SecurityAuditFilter{ResourceType: "vault_secret", ResourceID: created.ID})
	if err != nil {
		t.Fatal(err)
	}
	actions := map[string]bool{}
	for _, audit := range audits {
		actions[audit.Action] = true
		data, _ := json.Marshal(audit)
		if strings.Contains(string(data), vaultTestPlaintext) || strings.Contains(string(data), "rotated-secret") || strings.Contains(string(data), "must-not-be-logged") {
			t.Fatalf("audit leaked sensitive data: %s", data)
		}
	}
	for _, action := range []string{"vault.accessed", "vault.injected", "vault.injection_denied", "vault.rotated"} {
		if !actions[action] {
			t.Errorf("missing audit %s in %+v", action, actions)
		}
	}
}

func TestVaultSharedGrantsAndURLBoundaries(t *testing.T) {
	svc, project := newVaultFixture(t)
	private := createVaultSecret(t, svc, project.ID, "private")
	other := &Identity{UserID: 2, Username: "other", Source: SourceAPI, Scopes: []string{"envs:read", "envs:write"}}
	if err := svc.db.Create(&store.User{ID: 2, Username: "other", DisplayName: "other", PasswordHash: "x"}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetSecret(other, private.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("private access err=%v", err)
	}
	shared, err := svc.CreateSecret(agentAdminIdentity(), CreateVaultSecretInput{ProjectID: project.ID, Name: "shared", Type: "header", HeaderName: "X-API-Key", Scope: "shared", AllowedPatterns: []string{"https://*.example.com/api/*", "https://exact.example.com:8443/api"}, Plaintext: "shared-secret"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetSecret(other, shared.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("ungranted shared access err=%v", err)
	}
	if err := svc.GrantSecret(agentAdminIdentity(), shared.ID, other.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetSecret(other, shared.ID); err != nil {
		t.Fatalf("granted shared access err=%v", err)
	}

	allowed := []string{"https://sub.example.com/api/models", "https://exact.example.com:8443/api"}
	for _, target := range allowed {
		req := httptest.NewRequest("GET", target, nil)
		if _, err := svc.InjectIntoRequest(other, shared.ID, req); err != nil || req.Header.Get("X-API-Key") != "shared-secret" {
			t.Fatalf("allowed %s header=%q err=%v", target, req.Header.Get("X-API-Key"), err)
		}
	}
	denied := []string{"https://example.com/api/models", "https://sub.example.com.evil.net/api/models", "https://exact.example.com/api", "http://sub.example.com/api/models", "https://sub.example.com/other"}
	for _, target := range denied {
		req := httptest.NewRequest("GET", target, nil)
		if _, err := svc.InjectIntoRequest(other, shared.ID, req); !errors.Is(err, ErrForbidden) {
			t.Errorf("denied %s err=%v", target, err)
		}
		if req.Header.Get("X-API-Key") != "" {
			t.Errorf("denied %s received secret", target)
		}
	}
}

func TestVaultSupportsDeclaredSecretTypes(t *testing.T) {
	for _, kind := range []string{"bearer", "header", "api_key", "basic"} {
		t.Run(kind, func(t *testing.T) {
			svc, project := newVaultFixture(t)
			secret, err := svc.CreateSecret(agentAdminIdentity(), CreateVaultSecretInput{ProjectID: project.ID, Name: "typed-" + kind, Type: kind, Scope: "private", AllowedPatterns: []string{"https://api.example.com/*"}, Plaintext: "typed-secret"})
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("GET", "https://api.example.com/v1", nil)
			if _, err := svc.InjectIntoRequest(agentAdminIdentity(), secret.ID, req); err != nil {
				t.Fatal(err)
			}
			expected := "typed-secret"
			if kind == "bearer" {
				expected = "Bearer typed-secret"
			}
			if req.Header.Get("Authorization") != expected {
				t.Fatalf("header=%q want %q", req.Header.Get("Authorization"), expected)
			}
		})
	}
}

func TestVaultUnavailableWithoutEncryptionKey(t *testing.T) {
	valid, project := newVaultFixture(t)
	secret := createVaultSecret(t, valid, project.ID, "private")
	unavailable := NewVaultService(valid.db, nil)
	_, err := unavailable.CreateSecret(agentAdminIdentity(), CreateVaultSecretInput{ProjectID: project.ID, Name: "no-key", Type: "bearer", Scope: "private", AllowedPatterns: []string{"https://api.example.com/*"}, Plaintext: "secret"})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("create err=%v", err)
	}
	if _, err := unavailable.RotateSecret(agentAdminIdentity(), secret.ID, "new-secret"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("rotate err=%v", err)
	}
	req := httptest.NewRequest("GET", "https://api.example.com/v1/models", nil)
	if _, err := unavailable.InjectIntoRequest(agentAdminIdentity(), secret.ID, req); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("inject err=%v", err)
	}
	if req.Header.Get("Authorization") != "" {
		t.Fatal("unavailable vault injected a value")
	}
}
