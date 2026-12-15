# Custom AI Models and Figma MCP Generation Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add multi-model custom AI configuration with three wire protocols and optional PRD/Figma design inputs to the existing two-stage test-case generation flow.

**Architecture:** Extend SettingsService with an encrypted AI model registry and hot-replaced runtime providers. Use protocol adapters behind the existing Provider interface, prefetch Figma design text/screenshots through a dedicated outbound Streamable HTTP MCP client, and persist generation snapshots so retries never revisit Figma.

**Tech Stack:** Go 1.27, Gin, GORM, SQLite/PostgreSQL, OpenAPI/oapi-codegen, Vue 3, TypeScript, Element Plus, Vitest.

---

## File map

- `internal/ai/provider.go`, `message.go`, `openai.go`: shared Provider and existing Chat Completions implementation.
- `internal/ai/openai_responses.go`, `anthropic.go`, `http_client.go`: new protocol adapters and bounded JSON HTTP helper.
- `internal/figma/mcp.go`, `url.go`: outbound MCP session/tool client and Figma frame URL parser.
- `internal/service/aimodels.go`, `settings.go`, `holder.go`: encrypted registry, legacy migration, runtime resolution and Figma settings.
- `internal/service/generation.go`, `internal/ai/prompts/*`: optional sources, design snapshots, model selection and prompt composition.
- `internal/store/models.go`, `migrations/000023_custom_ai_models.*`, `000024_generation_designs.*`: persistence.
- `internal/api/aimodels.go`, `settings.go`, `generations.go`, `server.go`: REST handlers and generated OpenAPI types.
- `api/openapi.yaml`, `internal/api/gen.go`, `web/src/api/types.ts`: API source of truth and generated artifacts.
- `web/src/views/IntegrationsView.vue`, `web/src/components/GenerationWizardDialog.vue`, `web/src/api/litmus.ts`: administrator and generation UI.
- `cmd/server/main.go`: runtime wiring and generation options.

### Task 1: Multimodal Provider message and protocol adapters

**Files:**
- Modify: `internal/ai/provider.go`, `internal/ai/openai.go`
- Create: `internal/ai/message.go`, `internal/ai/http_client.go`, `internal/ai/openai_responses.go`, `internal/ai/anthropic.go`
- Test: `internal/ai/openai_responses_test.go`, `internal/ai/anthropic_test.go`, `internal/ai/openai_test.go`

- [ ] **Step 1: Write failing adapter tests**

Add table-driven tests which start an `httptest.Server`, configure the model as `model-under-test`, send one text message plus `Image{MIMEType: "image/png", Data: []byte{0x89, 0x50}}`, and assert the exact request:

```go
func TestOpenAIResponsesTextAndImage(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" || r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil { t.Fatal(err) }
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"output_text":"ok"}`))
	}))
	defer srv.Close()
	p, err := NewOpenAIResponses(srv.URL, "secret", "model-under-test", 0.2, srv.Client())
	if err != nil { t.Fatal(err) }
	text, err := p.ChatCompletion(context.Background(), []Message{{
		Role: "user", Content: "inspect", Images: []Image{{MIMEType: "image/png", Data: []byte{0x89, 0x50}}},
	}})
	if err != nil || text != "ok" { t.Fatalf("text=%q err=%v", text, err) }
	if got["model"] != "model-under-test" { t.Fatalf("payload=%v", got) }
}

func TestAnthropicMessagesTextAndImage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "secret" || r.Header.Get("anthropic-version") == "" {
			t.Errorf("unexpected Anthropic request")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"ok"}]}`))
	}))
	defer srv.Close()
	p, err := NewAnthropic(srv.URL, "secret", "model-under-test", 0, srv.Client())
	if err != nil { t.Fatal(err) }
	text, err := p.ChatCompletion(context.Background(), []Message{{Role: "user", Content: "inspect"}})
	if err != nil || text != "ok" { t.Fatalf("text=%q err=%v", text, err) }
}
```

Add Chat Completions assertions for an `image_url` whose URL begins with `data:image/png;base64,`, Responses assertions for `input_text/input_image`, Anthropic assertions for `image.source.base64`, non-2xx redaction, malformed JSON, empty content, and Responses `output[].content[].output_text` fallback.

- [ ] **Step 2: Run the focused tests and verify RED**

Run: `go test ./internal/ai -run 'Test(OpenAIResponses|Anthropic|OpenAICompat)' -count=1`
Expected: compilation failure because `Image`, `NewOpenAIResponses`, and `NewAnthropic` do not exist.

- [ ] **Step 3: Implement the shared message and bounded HTTP helper**

```go
package ai

type Image struct {
	MIMEType string
	Data     []byte
}

type Message struct {
	Role    string  `json:"role"`
	Content string  `json:"content"`
	Images  []Image `json:"-"`
}
```

Move the existing `Message` declaration to `message.go`. Add `NewOpenAIResponses` and `NewAnthropic` constructors returning errors for blank BaseURL/APIKey/model. Both clients store the injected `*http.Client`, model and temperature. Implement `postJSON` with a 1MiB response limit, JSON encoding/decoding, caller-provided headers, status checking, and replacement of every supplied secret with `***` before returning error snippets.

Use these protocol payload rules exactly:

```go
// Chat Completions user content
[]any{map[string]any{"type": "text", "text": m.Content}, map[string]any{
	"type": "image_url", "image_url": map[string]any{"url": "data:" + img.MIMEType + ";base64," + base64.StdEncoding.EncodeToString(img.Data)},
}}

// Responses user content
[]any{map[string]any{"type": "input_text", "text": m.Content}, map[string]any{
	"type": "input_image", "image_url": "data:" + img.MIMEType + ";base64," + base64.StdEncoding.EncodeToString(img.Data),
}}

// Anthropic user content
[]any{map[string]any{"type": "text", "text": m.Content}, map[string]any{
	"type": "image", "source": map[string]any{"type": "base64", "media_type": img.MIMEType, "data": base64.StdEncoding.EncodeToString(img.Data)},
}}
```

Anthropic system messages are combined into the top-level `system` field; only non-system messages appear in `messages`. Set `max_tokens` to 8192. Parse all textual Anthropic content blocks in order.

- [ ] **Step 4: Run adapter and existing AI tests**

Run: `go test ./internal/ai -count=1`
Expected: all existing and new tests PASS; request bodies contain no Go byte slice formatting.

- [ ] **Step 5: Commit**

```bash
git add internal/ai
git commit -m "feat: add multimodal AI protocol adapters"
```

### Task 2: AI model registry persistence and runtime resolution

**Files:**
- Create: `migrations/000023_custom_ai_models.up.sql`, `migrations/000023_custom_ai_models.down.sql`
- Modify: `internal/store/models.go`, `internal/service/settings.go`
- Test: `internal/store/migrate_test.go`, `internal/service/aimodels_test.go`

- [ ] **Step 1: Write failing migration and runtime tests**

Assert migration 23 creates `ai_models` and adds nullable `ai_generation_sessions.model_id`. Create a model, verify `api_key_ciphertext` does not equal the plaintext and verify `AIRuntime.Resolve(0)` returns the default while `Resolve(id)` returns the selected enabled model.

```go
func TestAIRuntimeResolveRejectsDisabledModel(t *testing.T) {
	rt := AIRuntime{Models: map[int64]AIModelRuntime{7: {Enabled: false}}}
	if _, err := rt.Resolve(7); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("err=%v, want ErrInvalidArgument", err)
	}
}
```

- [ ] **Step 2: Verify RED**

Run: `go test ./internal/store ./internal/service -run 'Test(CustomAIModelMigration|AIRuntimeResolve)' -count=1`
Expected: failure because migration 23, `AIModelRuntime`, and `Resolve` are absent.

- [ ] **Step 3: Add the migration and model types**

Migration 23 uses portable SQL:

```sql
CREATE TABLE IF NOT EXISTS ai_models (
    id BIGINT PRIMARY KEY,
    api_format TEXT NOT NULL,
    model_id TEXT NOT NULL,
    display_name TEXT NOT NULL DEFAULT '',
    base_url TEXT NOT NULL,
    api_key_ciphertext TEXT NOT NULL,
    temperature REAL NOT NULL DEFAULT 0,
    vision_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    is_default BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_ai_models_default ON ai_models(is_default) WHERE is_default = TRUE;
ALTER TABLE ai_generation_sessions ADD COLUMN model_id BIGINT REFERENCES ai_models(id);
```

The down migration runs `ALTER TABLE ai_generation_sessions DROP COLUMN model_id;` and then drops `ai_models`; current SQLite and PostgreSQL both support this syntax. Add GORM `AIModel` and nullable `AIGenerationSession.ModelID`.

Extend `AIRuntime` without removing existing `Provider/Type/Model`:

```go
type AIModelRuntime struct {
	ID          int64
	DisplayName string
	Provider    ai.Provider
	Type        string
	Model       string
	Vision      bool
	Enabled     bool
}

func (r AIRuntime) Resolve(id int64) (AIModelRuntime, error) {
	if id == 0 {
		return AIModelRuntime{Provider: r.Provider, Type: r.Type, Model: r.Model, Vision: r.DefaultVision, Enabled: r.Provider != nil}, nil
	}
	m, ok := r.Models[id]
	if !ok || !m.Enabled || m.Provider == nil { return AIModelRuntime{}, fmt.Errorf("%w: 模型不可用", ErrInvalidArgument) }
	return m, nil
}
```

`AIRuntime.Models`、`DefaultModelID` and `DefaultVision` are rebuilt atomically. Default resolution returns the explicitly selected registry model when present, and otherwise preserves the legacy mock/config Provider.

- [ ] **Step 4: Verify GREEN**

Run: `go test ./internal/store ./internal/service -run 'Test(CustomAIModelMigration|AIRuntimeResolve|MigrateSQLite)' -count=1`
Expected: PASS on SQLite and portable schema assertions.

- [ ] **Step 5: Commit**

```bash
git add migrations/000023_custom_ai_models.* internal/store/models.go internal/store/migrate_test.go internal/service/settings.go internal/service/aimodels_test.go
git commit -m "feat: persist custom AI model registry"
```

### Task 3: Encrypted model CRUD, legacy migration and connectivity tests

**Files:**
- Create: `internal/service/aimodels.go`
- Modify: `internal/service/settings.go`
- Test: `internal/service/aimodels_test.go`, `internal/service/settings_test.go`

- [ ] **Step 1: Write failing service tests**

Cover create/list/update/delete, blank API Key update, default uniqueness, referenced/default deletion returning `ErrConflict`, disabled model rejection, hot rebuild, and legacy settings migration. For connectivity, use a real httptest upstream and assert the service sends `ping` without persisting the candidate.

```go
func TestUpdateAIModelBlankKeyPreservesCiphertext(t *testing.T) {
	s, db := newAIModelServiceForTest(t)
	created, err := s.CreateAIModel(adminIdentity(), AIModelInput{APIFormat: "openai-chat", ModelID: "gpt-test", BaseURL: "https://example.com/v1", APIKey: "original"})
	if err != nil { t.Fatal(err) }
	_, err = s.UpdateAIModel(adminIdentity(), created.ID, AIModelPatch{DisplayName: ptr("renamed")})
	if err != nil { t.Fatal(err) }
	var row store.AIModel
	if err := db.First(&row, created.ID).Error; err != nil { t.Fatal(err) }
	plain, err := store.Decrypt(testEncryptionKey(t), row.APIKeyCiphertext)
	if err != nil || string(plain) != "original" { t.Fatalf("plaintext=%q err=%v", plain, err) }
}
```

- [ ] **Step 2: Verify RED**

Run: `go test ./internal/service -run 'Test(AIModel|UpdateAIModel|LegacyAIModel)' -count=1`
Expected: missing service methods.

- [ ] **Step 3: Implement model service methods on SettingsService**

Define `AIModelInput`, `AIModelPatch`, and masked `AIModelView`. Validate API format against `openai-chat/openai-responses/anthropic-messages`, require model ID/BaseURL on create, require an initial API Key, enforce temperature 0～2, and normalize BaseURL trailing slashes. Use `SecurityConfig.EncryptionKeyBytes()` with `store.Encrypt/Decrypt`.

`Rebuild` queries all models, decrypts keys, constructs protocol providers, populates `AIRuntime.Models`, and selects the enabled default as `Provider/Type/Model`. If the table is empty, seed one default `openai-chat` model from the complete legacy AI snapshot before building; if legacy type is mock, preserve the existing mock runtime. Any newly saved or deleted model triggers Rebuild.

`TestAIModel` constructs a transient provider and calls:

```go
ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
defer cancel()
_, err = provider.ChatCompletion(ctx, []ai.Message{{Role: "user", Content: "Reply with OK."}})
```

For a saved model, blank candidate API Key means decrypt the stored key; candidate tests never write the database.

- [ ] **Step 4: Run service and regression tests**

Run: `go test ./internal/service -count=1`
Expected: all model tests and existing settings/defect/code-analysis tests PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/service/aimodels.go internal/service/aimodels_test.go internal/service/settings.go internal/service/settings_test.go
git commit -m "feat: manage encrypted custom AI models"
```

### Task 4: Outbound Figma MCP client

**Files:**
- Create: `internal/figma/mcp.go`, `internal/figma/url.go`
- Test: `internal/figma/mcp_test.go`, `internal/figma/url_test.go`

- [ ] **Step 1: Write failing MCP and URL tests**

Use an httptest MCP server that requires Bearer auth, returns `Mcp-Session-Id` on initialize, requires that header on subsequent calls, and responds to tools/list plus both tools/call operations. Assert returned text, PNG bytes and MIME. Test JSON-RPC errors, `result.isError`, missing tools, response limits, and token redaction.

```go
func TestParseDesignURL(t *testing.T) {
	got, err := ParseDesignURL("https://www.figma.com/design/abc123/My-File?node-id=12-34")
	if err != nil { t.Fatal(err) }
	if got.FileKey != "abc123" || got.NodeID != "12:34" { t.Fatalf("got=%+v", got) }
	if _, err := ParseDesignURL("https://www.figma.com/design/abc123/My-File"); err == nil {
		t.Fatal("missing node-id must fail")
	}
}
```

- [ ] **Step 2: Verify RED**

Run: `go test ./internal/figma -count=1`
Expected: package or functions missing.

- [ ] **Step 3: Implement session and fixed tool calls**

Define `DesignRef`, `Snapshot`, and `Client`. Each `Ping` or `FetchSnapshot` creates an independent session so concurrent generations never share mutable session IDs. POST JSON-RPC 2.0 with protocol `2024-11-05`, send `notifications/initialized`, propagate `Mcp-Session-Id`, and use a 60s HTTP timeout. Require `get_design_context` and `get_screenshot` during Ping.

```go
type DesignRef struct { URL, FileKey, NodeID string }
type Snapshot struct {
	Ref            DesignRef
	Content        string
	Screenshot     []byte
	ScreenshotMIME string
}

type DesignFetcher interface {
	Ping(ctx context.Context) error
	FetchSnapshot(ctx context.Context, ref DesignRef) (*Snapshot, error)
}
```

`FetchSnapshot` calls only those fixed tool names with `fileKey/nodeId`, concatenates text content, and decodes MCP image content (`data`, `mimeType`). Reject empty text, empty screenshot, unsupported MIME, text over 200KiB and screenshot over 5MiB. Return errors wrapping `ErrMCPUnavailable` or `ErrInvalidDesign`.

- [ ] **Step 4: Verify GREEN**

Run: `go test ./internal/figma -count=1`
Expected: all protocol, limit and URL tests PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/figma
git commit -m "feat: add outbound Figma MCP client"
```

### Task 5: Figma integration settings and generation options

**Files:**
- Modify: `internal/service/settings.go`, `internal/service/aimodels.go`, `internal/api/settings.go`, `api/openapi.yaml`
- Create: `internal/api/aimodels.go`, `internal/api/aimodels_test.go`
- Test: `internal/service/settings_test.go`, `internal/api/settings_test.go`

- [ ] **Step 1: Write failing settings and API tests**

Assert Figma URL/Token use the same masked nullable semantics as GitLab, Token encrypts, Rebuild swaps the Figma Holder, non-admins receive 403, and generation options contain no URL or secret:

```go
type GenerationOptions struct {
	Models           []AIModelOption `json:"models"`
	FigmaMCPEnabled  bool            `json:"figma_mcp_enabled"`
}
```

Test candidate and saved Figma connection endpoints against the fake MCP server, including incompatible tool lists returning 400.

- [ ] **Step 2: Verify RED**

Run: `go test ./internal/service ./internal/api -run 'Test(Figma|GenerationOptions|AIModelAPI)' -count=1`
Expected: missing Figma fields and handlers.

- [ ] **Step 3: Implement settings, holders and OpenAPI handlers**

Add `SettingFigmaMCPURL`, `SettingFigmaMCPAccessToken`, snapshot/view/patch fields and `Figma *Holder[figma.DesignFetcher]` to IntegrationHolders. Extend `integrationsPatchOf` and the empty-patch check. `Rebuild` creates a Figma client for a nonblank URL or stores nil.

Add admin model routes and connection-test handlers exactly as specified, plus authenticated `GET /api/v1/generation-options`. Model options include only ID, display name, model ID, default and vision flags. Figma test accepts a candidate URL/Token or reuses the saved Token when blank.

Update `api/openapi.yaml`, then run `make generate` so `internal/api/gen.go` and `web/src/api/types.ts` are regenerated. Do not hand-edit generated files after generation.

- [ ] **Step 4: Verify GREEN**

Run: `go test ./internal/service ./internal/api -run 'Test(Figma|GenerationOptions|AIModel)' -count=1`
Expected: PASS, responses contain masked or omitted secrets only.

- [ ] **Step 5: Commit**

```bash
git add api/openapi.yaml internal/api internal/service web/src/api/types.ts
git commit -m "feat: expose model and Figma integration APIs"
```

### Task 6: Generation design snapshots and optional PRD service flow

**Files:**
- Create: `migrations/000024_generation_designs.up.sql`, `migrations/000024_generation_designs.down.sql`
- Modify: `internal/store/models.go`, `internal/service/generation.go`, `internal/ai/prompts/prompts.go`, `internal/ai/prompts/plan_user.tmpl`, `internal/ai/prompts/cases_user.tmpl`
- Test: `internal/service/generation_test.go`, `internal/ai/prompts/prompts_test.go`

- [ ] **Step 1: Write the four-input-matrix failing tests**

Use a fake DesignFetcher counting calls and a mock Provider. Assert PRD-only, design-only, both and neither; non-vision plus design; invalid Figma URL; MCP failure creating no session; plan + cases + regenerate using exactly one fetched snapshot.

```go
func TestCreateGenerationDesignOnlyReusesSnapshot(t *testing.T) {
	s, fetcher, provider := newGenerationWithDesignFakes(t)
	detail, err := s.CreateGeneration(context.Background(), adminIdentity(), projectID, GenerationInput{
		Source: PRDSourceNone, DesignRef: "https://www.figma.com/design/abc/File?node-id=1-2", ModelID: 9,
	})
	if err != nil { t.Fatal(err) }
	if detail.Session.PRDContent != "" || detail.Design == nil { t.Fatalf("detail=%+v", detail) }
	if _, err := s.GenerateCases(context.Background(), adminIdentity(), detail.Session.ID); err != nil { t.Fatal(err) }
	if _, err := s.Regenerate(context.Background(), adminIdentity(), detail.Session.ID, RegenerateTargetPlan); err != nil { t.Fatal(err) }
	if fetcher.Calls() != 1 { t.Fatalf("MCP calls=%d, want 1", fetcher.Calls()) }
	if provider.ImageCalls() == 0 { t.Fatal("design screenshot was not sent to Provider") }
}
```

- [ ] **Step 2: Verify RED**

Run: `go test ./internal/service ./internal/ai/prompts -run 'Test(CreateGeneration.*Design|Generation.*Input|PlanMessages|CaseMessages)' -count=1`
Expected: missing source/design/model fields and snapshot behavior.

- [ ] **Step 3: Add snapshot persistence and service implementation**

Migration 24 creates `ai_generation_designs` with session PK/FK cascade, design_ref/file_key/node_id, content, `screenshot BYTEA`, screenshot_mime and created_at. Add store types without loading design rows in session list queries.

Add:

```go
const PRDSourceNone PRDSource = "none"

type GenerationInput struct {
	Source    PRDSource
	Ref       string
	Content   string
	ModelID   int64
	DesignRef string
}
```

Validate at least one non-empty source before external calls. Resolve `ModelID` once at creation; a design requires `Vision`. Fetch PRD and design before inserting the session, insert session and design in one transaction, and record actual Provider/model. `GeneratePlan` and `GenerateCases` load the snapshot and call the selected stored model; disabled selected models fail regeneration, while legacy NULL model IDs use the current default.

Change prompt signatures to:

```go
func PlanMessages(prd string, design *DesignPrompt) ([]ai.Message, error)
func CaseMessages(prd string, design *DesignPrompt, items []PlanItemPrompt, knowledge string) ([]ai.Message, error)
```

`DesignPrompt` contains text and `ai.Image`. Templates render only non-empty PRD/design sections. RAG keywords combine PRD and design text. Deleting a session cascades the design snapshot.

- [ ] **Step 4: Verify GREEN and existing generation regressions**

Run: `go test ./internal/service ./internal/ai/prompts -count=1`
Expected: all four combinations and existing Feishu/RAG/review tests PASS; MCP call count remains one.

- [ ] **Step 5: Commit**

```bash
git add migrations/000024_generation_designs.* internal/store/models.go internal/service/generation.go internal/service/*generation*test.go internal/ai/prompts
git commit -m "feat: generate from optional PRD and Figma snapshots"
```

### Task 7: Generation REST wiring and application assembly

**Files:**
- Modify: `api/openapi.yaml`, `internal/api/generations.go`, `internal/api/server.go`, `cmd/server/main.go`
- Test: `internal/api/generations_test.go`, `cmd/server/main_test.go`

- [ ] **Step 1: Write failing API tests**

Extend POST generation tests with model_id/design_ref and source=none. Assert 400 for neither, 400 for non-vision, 502 for MCP upstream errors, and response metadata containing model ID plus design ref/MIME but no screenshot bytes. Assert PAT scope and project identity checks still run.

- [ ] **Step 2: Verify RED**

Run: `go test ./internal/api ./cmd/server -run 'Test(CreateGeneration|Generation.*Design)' -count=1`
Expected: generated request fields are absent.

- [ ] **Step 3: Update OpenAPI, handlers and main wiring**

Add `none` to GenerationSource, optional `model_id/design_ref`, `GenerationDesignInfo`, and model_id to GenerationInfo. Map upstream Figma errors to 502/400/413. Extend both `generationInfoOf` and `generationDetailOf` without exposing binary screenshot data.

Construct IntegrationHolders with Figma, pass it into GenerationService, and keep the same AI Holder for defect/code-analysis default-model usage. EnsureSettings performs model migration before the first generation can be served. Run `make generate` after all OpenAPI edits.

- [ ] **Step 4: Verify GREEN**

Run: `go test ./internal/api ./cmd/server -count=1`
Expected: all generation API, permission and server assembly tests PASS.

- [ ] **Step 5: Commit**

```bash
git add api/openapi.yaml internal/api cmd/server web/src/api/types.ts
git commit -m "feat: expose Figma generation through REST"
```

### Task 8: Administrator model and Figma UI

**Files:**
- Modify: `web/src/views/IntegrationsView.vue`, `web/src/api/litmus.ts`, `web/src/locales/zh-CN.json`
- Create: `web/src/components/AIModelEditDialog.vue`, `web/src/components/AIModelEditDialog.spec.ts`, `web/src/views/IntegrationsView.spec.ts`

- [ ] **Step 1: Write failing Vue tests**

Mount with real Vue `createApp` following `FieldValueText.spec.ts` style. Test model list loading, three API format choices, conditional vision checkbox, blank secret update, default action, disabled deletion explanation, candidate connection test, and Figma Token placeholder/reset.

- [ ] **Step 2: Verify RED**

Run: `npm test -- --run src/components/AIModelEditDialog.spec.ts src/views/IntegrationsView.spec.ts`
Expected: components/functions do not exist.

- [ ] **Step 3: Implement typed API functions and UI**

Add typed wrappers for model CRUD/default/test, generation options and Figma test. Replace the single AI card with a model table and `AIModelEditDialog`. The dialog contains API format, model ID, display name, API Key, Base URL, temperature, vision, and a real-request warning beside the test button. Keep Feishu/GitLab cards unchanged and add the Figma MCP card.

API Key/Token inputs are password fields; blank edit submissions omit the secret; successful saves clear local secret state. Disable Save/Test while requests run and display backend messages through `errorMessage`.

- [ ] **Step 4: Verify GREEN**

Run: `npm test -- --run src/components/AIModelEditDialog.spec.ts src/views/IntegrationsView.spec.ts`
Expected: all focused tests PASS.

- [ ] **Step 5: Commit**

```bash
git add web/src
git commit -m "feat: add custom model and Figma settings UI"
```

### Task 9: Generation wizard optional inputs and model selection

**Files:**
- Modify: `web/src/components/GenerationWizardDialog.vue`, `web/src/views/GenerationReviewView.vue`, `web/src/locales/zh-CN.json`
- Create: `web/src/components/GenerationWizardDialog.spec.ts`

- [ ] **Step 1: Write failing interaction tests**

Cover opening/reset, generation options loading, PRD-only, design-only, both, neither, Figma node-id requirement, filtering to vision models, no available vision model, and payload field mapping.

```ts
it('requires at least one complete input', async () => {
	const form = newGenerationForm()
	form.prdEnabled = false
	form.designEnabled = false
	expect(validateGenerationForm(form)).toBe('generations.wizard.inputRequired')
})

it('design-only submits none and preserves design URL', () => {
	const form = newGenerationForm()
	form.prdEnabled = false
	form.designEnabled = true
	form.designRef = 'https://www.figma.com/design/abc/File?node-id=1-2'
	form.modelId = '9'
	expect(generationPayload(form)).toMatchObject({ source: 'none', design_ref: form.designRef, model_id: '9' })
})
```

- [ ] **Step 2: Verify RED**

Run: `npm test -- --run src/components/GenerationWizardDialog.spec.ts`
Expected: validation/helpers absent.

- [ ] **Step 3: Implement wizard behavior**

Load generation options when the dialog opens. Default to the registry default model. PRD and design switches are independent; PRD fields preserve text/upload/Feishu behavior. Design shows only the Figma frame/component URL field and an unavailable-MCP message when necessary. Enabling design filters models to `vision=true`; if the selected model disappears, select the default vision model or blank.

`validateGenerationForm` returns specific i18n keys for neither, incomplete PRD, incomplete design, and missing model. `generationPayload` emits `source/ref/content/model_id/design_ref` exactly; source none omits PRD ref/content. Keep the existing submit/review navigation. Update `GenerationReviewView.vue` to show the selected model display name, optional PRD source and optional Figma design link from generation metadata without rendering or downloading the stored screenshot.

- [ ] **Step 4: Verify GREEN and all frontend tests**

Run: `npm test`
Expected: all existing and new tests PASS.

- [ ] **Step 5: Commit**

```bash
git add web/src/components/GenerationWizardDialog.vue web/src/components/GenerationWizardDialog.spec.ts web/src/views/GenerationReviewView.vue web/src/locales/zh-CN.json
git commit -m "feat: allow PRD and Figma inputs in generation wizard"
```

### Task 10: Documentation and full verification

**Files:**
- Modify: `README.md`, `docs/PRD.md`, `docs/design-decisions.md`, `config.example.yaml`, `CHANGELOG.md`
- Verify: all generated files and working tree

- [ ] **Step 1: Update behavior documentation**

Document three model protocols, multiple models/default/vision, encrypted Figma MCP settings, optional PRD/design at least one, fixed frame/component links, snapshot reuse, real-token connectivity tests, and unchanged default-model behavior for defect/code analysis. Do not add a new release version or historical changelog entry.

- [ ] **Step 2: Run complete backend verification**

Run: `gofmt -w internal/ai internal/figma internal/service internal/api internal/store cmd/server && go test ./... -count=1 && go vet ./...`
Expected: exit 0, no failing packages.

- [ ] **Step 3: Run frontend, generation and binary verification**

Run: `make generate docs-spec && npm test --prefix web && npm run build --prefix web && npm audit --prefix web && make build`
Expected: exit 0, generated files stable on a second `make generate`, audit reports 0 vulnerabilities.

- [ ] **Step 4: Check security and repository state**

Run: `git diff --check && git status --short && git log --oneline --decorate -12`
Expected: no whitespace errors, no unintended files, no API Keys/Tokens in diffs or logs, and each completed task has its own commit.

- [ ] **Step 5: Commit documentation and report readiness**

```bash
git add README.md docs/PRD.md docs/design-decisions.md config.example.yaml CHANGELOG.md api/openapi.yaml internal/docssite/assets/openapi.yaml
git commit -m "docs: document custom AI and Figma generation"
```

Do not push, create a PR, merge, tag, or create a Release without a separate user request.
