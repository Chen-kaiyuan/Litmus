<div align="center">
  <img src="web/public/favicon.svg" alt="Litmus Logo" width="72">

  <h1>Litmus</h1>

  <p><a href="README.md">中文</a> · <strong>English</strong></p>

  <p><strong>An AI-powered testing platform for internal teams</strong></p>
  <p>From PRD / Figma inputs to auditable test cases, execution, defects, and shared knowledge.</p>
  <p>Single Go binary · SQLite by default / PostgreSQL optional · Self-hosted · API-first</p>

  <p>
    <a href="CHANGELOG.md"><img src="https://img.shields.io/badge/V2.0-Case%20Designer-863bff" alt="V2.0 Case Designer"></a>
    <a href="#tech-stack"><img src="https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white" alt="Go 1.27+"></a>
    <a href="#tech-stack"><img src="https://img.shields.io/badge/Vue-3-42b883?logo=vuedotjs&logoColor=white" alt="Vue 3"></a>
    <a href="#configuration"><img src="https://img.shields.io/badge/SQLite%20%2F%20PostgreSQL-supported-336791" alt="SQLite and PostgreSQL"></a>
  </p>

  <p>
    <a href="#quick-start">Quick Start</a> ·
    <a href="#feature-overview">Features</a> ·
    <a href="#case-designer">Case Designer</a> ·
    <a href="#configuration">Configuration</a> ·
    <a href="#api">API</a> ·
    <a href="#documentation">Documentation</a>
  </p>
</div>

> **V2.0: Case Designer** introduces immutable Agent versions, pinned Sessions, resumable Runs, persistent Events/SSE, human approvals, and secure file handling. The project-level flag is disabled by default for gradual rollout; the V1 generation wizard, code analysis, and historical data remain available. Local and isolated release gates have passed, but this does not mean production rollout is complete. Production verification and sign-off are still pending, so the overall production release status remains **BLOCKED**.

## Quick Start

### Requirements

- **Go ≥ 1.27** (`go.mod` declares 1.27.4)
- **Node ≥ 22.12** (compatible with the current Vite 8 and locked vue-i18n runtime requirements)
- `make`; optional `openssl` for encryption key generation

### Build and Run

```bash
git clone https://github.com/Chen-kaiyuan/Litmus.git
cd Litmus
make build
./litmus
```

Open <http://localhost:8080>. On first startup with an empty user table, Litmus creates an administrator automatically. The default username is `admin`; unless a password is preset, a random password is printed **once in the startup log**. Change it immediately after signing in.

You can also preset the administrator before the first startup:

```bash
LITMUS_ADMIN_USERNAME=admin LITMUS_ADMIN_PASSWORD='replace-with-a-strong-password' ./litmus
```

By default, the server listens on `:8080`, uses the SQLite database `litmus.db`, and reads an optional `config.yaml`. See [Configuration](#configuration) for PostgreSQL, models, Feishu, GitLab, and Figma.

### Local Development

```bash
make dev            # Run frontend and backend; the frontend proxies /api to :8080
make dev-backend    # Backend only
make dev-frontend   # Frontend only
```

## Typical Use Cases

| What you want to do | How Litmus helps |
|---|---|
| Design test cases from a PRD / Figma | Use Case Designer or the original AI generation wizard with context snapshots, plan review, and case-by-case approval before publishing |
| Manage regression assets and execution | Module trees, case version chains, plan snapshots, step-level execution results, and failed-item-to-defect workflows |
| Review GitLab changes | MR / branch code analysis, six-dimension issue classification, HTML reports, and issue-to-defect drafts |
| Manage models and project rollout | Three-protocol model registry, real connection tests, and project-level Case Designer flags |
| Build project knowledge | Markdown knowledge base, version restore, unified document/defect/case search, and RAG |
| Integrate internal systems | OpenAPI, PATs, a stateless MCP endpoint, and GitLab/Feishu integrations |

## Feature Overview

| Capability | Implemented scope |
|---|---|
| **Case library** | Projects → module trees → cases; editable IDs `{project-code}-TC-{sequence}`; version chains, optimistic-lock conflict diffs, comparisons, and restore |
| **Case Designer** | AgentVersions, pinned Sessions, resumable Runs, Events/SSE, two-stage human approval, dry-run, SessionFiles, and project-level rollout |
| **AI generation** | Feishu document / upload / text PRDs and Figma independently or together; design context snapshots, plan and case-draft review, and full-batch regeneration |
| **Model registry** | OpenAI Chat, OpenAI Responses, and Anthropic Messages; CRUD, enable/disable, one default model, vision support flags, and real connection tests |
| **AI code analysis** | GitLab MR / branch / IID; correctness, boundary, security, performance, convention, and test-impact analysis; P0–P3, HTML reports, and reanalysis history |
| **Plans, execution, and defects** | Plan case snapshots, step-level results and attachments, defect state machine/assignment/comments, bidirectional case links, AI defect analysis, and drafts |
| **Knowledge and collaboration** | Markdown knowledge base, version restore, and FTS5 three-source search; bidirectional GitLab issue synchronization, Feishu notifications, and multi-project mappings |
| **Environments and variables** | Shared environments across projects; sensitive variables encrypted with AES-256-GCM, masked on read, and never returned in plaintext |
| **Permissions and security** | Identity permission matrix (full access by default when identity or permissions are unset), project management restricted to global admins; PAT scopes, session management, audit logs, and encrypted/masked secrets |
| **Open interfaces** | OpenAPI with 93 paths / 136 operations; stateless MCP endpoint with 15 tools; embedded documentation at `/docs` |
| **Frontend** | Workspace, case library, AI generation, Case Designer, code analysis, plan execution, defects, knowledge, dashboards, environments, and system settings |

## Case Designer

Case Designer runs alongside the original AI generation wizard and provides a resumable, auditable Agent control plane:

1. **Version pinning**: creating an Agent publishes immutable v1, and subsequent releases append AgentVersions. A new Session pins its version, non-sensitive model snapshot, encrypted environment snapshot, and tool budgets.
2. **Resumable execution**: Runs persist Events with `after_seq` replay and SSE reconnection. Follow-ups, cancellation, approval timeouts, and process restarts use the server-side state machine, leases, and fencing.
3. **Controlled tools and approvals**: the first Run pins the PRD/Figma context. Knowledge retrieval is not pinned as a snapshot; every call checks the current project, current identity permissions, and current PAT scope, including `knowledge:read`. Among the eight allowlisted tools, read tools support `allow/deny`, while plan and formal-case writes require human approval.
4. **Secure artifacts**: SessionFiles enforce size, extension, MIME, SHA, disk-name, and project-permission checks. Dry-run invokes the real model but does not create formal business artifacts.
5. **Rollout and compatibility**: `case_designer_enabled` is disabled by default and can only be changed by a global admin. Disabling it does not affect historical read access, the V1 generation wizard, or code analysis; Legacy data is not backfilled with fabricated Agent Events.

See the [V2.0 upgrade guide](docs/upgrade-v2.0.md) for upgrades, backup/restore, PostgreSQL UTC requirements, rollout, and rollback.

## Tech Stack

| Layer | Technologies |
|---|---|
| Backend | Go 1.27+, Gin, GORM |
| Database | Pure-Go modernc SQLite (no CGO, WAL) by default / optional PostgreSQL; shared golang-migrate migrations |
| API | OpenAPI spec-first with oapi-codegen generating server contracts and frontend types |
| AI | Model registry, three streaming protocol adapters, in-process Agent harness, and outbound Figma Streamable HTTP MCP client |
| Frontend | Vue 3, Element Plus, Pinia, vue-router, and vue-i18n (Chinese UI copy currently provided) |
| Rendering safety | marked + DOMPurify |
| Testing | Go test, Vitest + happy-dom, and Playwright; dedicated PostgreSQL and three-protocol live release gates |
| Build | `go:embed` embeds the frontend and documentation site; `make build` produces one binary |

## Configuration

Copy `config.example.yaml` to `config.yaml` and adjust it as needed. Real configuration is not committed, and every field can be overridden with `LITMUS_*` environment variables.

| Section | Purpose | Notes |
|---|---|---|
| `server` | Listen address | Defaults to `:8080` |
| `database` | Database | `sqlite` (default, `sqlite_path`) / `postgres` (`postgres_dsn`); PostgreSQL requires `TZ=UTC` |
| `ai` | Legacy single Provider / model seed | `mock` or `openai-compatible`; a complete compatible configuration seeds a default model only when the registry is empty |
| `feishu` | Feishu credentials | Shared by PRD document reading and group notifications; requires docx read and im:message permissions |
| `gitlab` | Bidirectional synchronization and code analysis | REST / webhook / optional SSH; webhook secrets must use static configuration |
| `security` | Encryption key | 32-byte Base64 key generated with `openssl rand -base64 32`; shared by model and integration credentials |

### PostgreSQL

```yaml
database:
  type: postgres
  postgres_dsn: "host=127.0.0.1 user=litmus password=CHANGE_ME dbname=litmus port=5432"
```

Migrations run automatically at startup. Existing migrations use timezone-naive `TIMESTAMP` values, so PostgreSQL mode requires the application process to use UTC. Set `TZ=UTC`; non-UTC processes fail before opening a database connection. SQLite is unaffected. Knowledge search uses ILIKE on PostgreSQL, while FTS5 is SQLite-only.

<details>
<summary><strong>Custom AI Models and Three Protocols</strong></summary>

Global admins should manage the model registry through **System Settings → AI Models**. Create, update, enable/disable, and default-model changes rebuild the runtime immediately. The default model is shared by AI generation, defect analysis, and code analysis.

| `api_format` | Common default Base URL | Fixed adapter endpoint |
|---|---|---|
| `openai-chat` | `https://api.openai.com/v1` | `POST {base_url}/chat/completions` |
| `openai-responses` | `https://api.openai.com/v1` | `POST {base_url}/responses` |
| `anthropic-messages` | `https://api.anthropic.com` | `POST {base_url}/v1/messages` |

Set the Base URL to the service root or version root; do not append the fixed endpoint again. For an OpenAI-compatible service, select `openai-chat` according to its actual version root. Example model creation request:

```http
POST /api/v1/ai-models
Content-Type: application/json

{
  "api_format": "openai-chat",
  "model_id": "gpt-4.1-mini",
  "display_name": "OpenAI Chat",
  "base_url": "https://api.openai.com/v1",
  "api_key": "CHANGE_ME",
  "temperature": 0.2,
  "vision_enabled": true,
  "enabled": true
}
```

- `GET/POST /api/v1/ai-models`: list / create models.
- `PATCH/DELETE /api/v1/ai-models/{modelId}`: update / delete; the default model and models referenced by generation sessions cannot be deleted.
- `POST /api/v1/ai-models/{modelId}/default`: make an enabled model the only default.
- `POST /api/v1/ai-models/test` and `POST /api/v1/ai-models/{modelId}/test`: test an unsaved candidate or a saved model.
- `GET /api/v1/generation-options`: list enabled models and Figma availability without exposing Base URLs or secrets.
- `POST /api/v1/projects/{projectId}/generations`: select a model by `model_id`, with PRD and `design_ref` support.

Model API keys are encrypted with AES-256-GCM before storage, and read APIs return only masked values. Leaving the key empty while editing preserves the existing value. Figma Tokens use the same mechanism.

</details>

<details>
<summary><strong>Figma MCP and the Original AI Generation Flow</strong></summary>

The Figma integration is an **outbound static Streamable HTTP MCP URL with an optional Bearer Token** configured by an administrator. It is not the platform's own inbound MCP endpoint. Admins can save and hot-reload it through **System Settings → Integrations**, or configure it through the API:

```http
PATCH /api/v1/integrations
Content-Type: application/json

{
  "figma_mcp": {
    "url": "https://figma.example.com/mcp",
    "access_token": "CHANGE_ME"
  }
}
```

`POST /api/v1/integrations/figma_mcp/test` performs a real handshake and tool check without automatically saving the candidate configuration. The client requires `get_design_context` and `get_screenshot`; a service missing either tool is considered incompatible.

- PRD sources can be `feishu`, `text`, or `upload`. Design input is optional, but at least one PRD or design input is required. For design-only input, use `source: "none"` and provide `design_ref`.
- A design link must be a complete HTTPS Figma design frame or component URL with a valid `node-id`.
- Design input requires an enabled model marked as vision-capable.
- Design context and screenshots are read once when the session is created and pinned for subsequent plans, drafts, and regeneration without repeated MCP calls.
- Review has two stages: select plan rows first, then generate and accept or reject individual case drafts. Formal cases are created only after acceptance.

</details>

<details>
<summary><strong>Legacy Provider, GitLab SSH, Local Mock, and Environment Variables</strong></summary>

`ai` is the legacy single-Provider configuration: `mock` supports local smoke tests, while a complete `openai-compatible` configuration seeds one enabled default model only when the registry is empty. Afterwards, use **System Settings → AI Models**. Feishu and GitLab runtime configuration is likewise managed by global admins through **System Settings → Integrations** and hot-reloaded after saving.

`gitlab.ssh_base_url` + `gitlab.ssh_key_path` is a static SSH data-source channel used only by code analysis, not synchronization. Full MR / branch URLs can fall back to git when HTTPS is unavailable; IID-only input still uses REST. Deploy keys should be read-only and authorized per target GitLab project.

Local Mock and encryption key example:

```yaml
ai:
  type: mock
  mock_responses:
    - '{"items": []}'
security:
  # Replace with real output from openssl rand -base64 32; never commit real secrets
  encryption_key: "CHANGE_ME"
```

A missing encryption key does not block startup, but saving sensitive values such as model API keys or Figma Tokens returns an explicit error.

Common environment variables: `LITMUS_SERVER_ADDR`, `LITMUS_DB_TYPE`, `LITMUS_DB_SQLITE_PATH`, `LITMUS_DB_POSTGRES_DSN`, `LITMUS_AI_TYPE`, `LITMUS_AI_BASE_URL`, `LITMUS_AI_API_KEY`, `LITMUS_AI_MODEL`, `LITMUS_FEISHU_APP_ID`, `LITMUS_FEISHU_APP_KEY`, `LITMUS_GITLAB_BASE_URL`, `LITMUS_GITLAB_API_TOKEN`, `LITMUS_GITLAB_WEBHOOK_SECRET`, `LITMUS_GITLAB_SSH_BASE_URL`, `LITMUS_GITLAB_SSH_KEY_PATH`, `LITMUS_ENCRYPTION_KEY`, `LITMUS_ADMIN_USERNAME`, `LITMUS_ADMIN_PASSWORD`.

</details>

## Repository Structure

<details>
<summary><strong>View the repository layout</strong></summary>

```text
litmus/
├── api/                 # OpenAPI contract (spec-first)
├── cmd/server/          # Entry point, wiring, routes, and static assets
├── config.example.yaml  # Configuration example; real config.yaml is not committed
├── docs/                # PRDs, ADRs, upgrade guides, and design decisions
├── internal/
│   ├── ai/              # V1 Provider adapters and prompts
│   ├── api/             # Generated contracts and HTTP handlers
│   ├── config/          # File and environment configuration
│   ├── harness/         # Agent tool execution, approvals, and recovery loop
│   ├── mcp/             # Inbound stateless MCP endpoint
│   ├── modelgateway/    # Three streaming model protocol adapters
│   ├── service/         # Business logic and identity permission checks
│   └── store/           # GORM, migrations, FTS search, and encryption
├── migrations/          # Shared SQLite / PostgreSQL migrations
├── web/                 # Vue 3 + Vite frontend
└── Makefile             # build / test / dev / generate
```

</details>

## Testing

```bash
make generate
make docs-spec-check
go test ./... -count=1
go vet ./...
go test -race ./internal/modelgateway ./internal/harness ./internal/service ./internal/api -count=1 -timeout=20m
go test -race ./internal/store -count=1 -timeout=10m
cd web
npm run test -- --run    # 21 test files, 189 Vitest tests
npm run build
```

You can also run `make test` for the full Go and frontend suites. Ordinary automation uses Mocks or httptest for external dependencies. See the [V2.0 upgrade guide](docs/upgrade-v2.0.md) for dedicated PostgreSQL, three-protocol live, backup/restore, and rollout gates. Mocks or SKIPs do not count as passed release verification.

## API

- **REST contract**: [api/openapi.yaml](api/openapi.yaml) (93 paths / 136 operations; `make generate` synchronizes server and frontend types).
- **Developer documentation**: `/docs`, with a Chinese REST API reference, request/response examples, cURL forms, MCP configuration, and version history.
- **Authentication**: session cookies for the Web UI; PATs for API calls (`Authorization: Bearer <token>`). Global administration and new PAT issuance require a Web session.
- **MCP endpoint**: `POST /api/v1/mcp`, stateless JSON-RPC 2.0 with PAT authentication and 15 tools.

## Documentation

| Document | Purpose |
|---|---|
| [V2.0 PRD](docs/PRD-v2.0.md) | Case Designer product requirements and acceptance baseline |
| [V2.0 upgrade guide](docs/upgrade-v2.0.md) | Upgrade, backup/restore, rollout, rollback, and actual release-gate evidence |
| [V2.0 architecture and ADRs](docs/superpowers/specs/2026-12-21-litmus-v2-design.md) | Control-plane, security, event, and recovery design |
| [V2.0 master plan](docs/superpowers/plans/2026-12-21-litmus-v2.md) | Task 1–20 implementation plan and completion status |
| [V1.1.0 PRD](docs/PRD-v1.1.0.md) / [Upgrade guide](docs/upgrade-v1.1.0.md) / [Design](docs/superpowers/specs/2026-12-15-custom-ai-figma-mcp-design.md) | Historical custom-model, Figma MCP, and generation-flow baseline |
| [V1.0.0 PRD](docs/PRD.md) / [Design decisions](docs/design-decisions.md) | Historical as-built baseline |
| [CHANGELOG](CHANGELOG.md) | Full version history |

## Roadmap

These are candidate directions, not release commitments:

- Automated execution: isolated Docker executors and Jenkins integration.
- AI code analysis enhancements: MR merge webhooks, token usage metrics, and model comparison.
- Vector search: PostgreSQL + pgvector.
- GitLab OAuth login and additional PRD source adapters.
- Additional languages: add English UI copy to the existing i18n framework.
