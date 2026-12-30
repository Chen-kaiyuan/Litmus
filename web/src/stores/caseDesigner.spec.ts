import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, expectTypeOf, it } from 'vitest'

import type { AgentRun, AgentEvent, AgentSession, PendingAction } from '@/api/caseDesigner'
import type { components } from '@/api/schema'

import { useCaseDesignerStore } from './caseDesigner'

function session(overrides: Partial<AgentSession> = {}): AgentSession {
  return {
    id: 'session-1',
    source: 'agent',
    project_id: 'project-1',
    agent_id: 'agent-1',
    agent_version_id: 'version-1',
    agent_version: 1,
    agent_name: 'Case Designer',
    title: '测试会话',
    model: 'GLM-5.4',
    message_count: 0,
    skill_snapshot: [],
    env_id: null,
    env_snapshot: [],
    env_snapshot_sha256: null,
    prd_source: 'none',
    prd_ref: null,
    design_ref: null,
    context_snapshotted: false,
    context_snapshot_sha256: null,
    status: 'idle',
    active_run_id: null,
    last_run_id: null,
    last_seq: 0,
    created_by: 'user-1',
    created_at: '2026-12-24T00:00:00Z',
    updated_at: '2026-12-24T00:00:00Z',
    ...overrides,
  }
}

function run(status: AgentRun['status']): AgentRun {
  return {
    id: `run-${status}`,
    session_id: 'session-1',
    attempt: 1,
    input: 'create cases',
    dry_run: false,
    revision_of_action_id: null,
    status,
    cancel_requested: status === 'cancelling',
    model_runtime_snapshot: {
      api_format: 'openai-chat',
      model_id: 'model-1',
      display_name: 'Model',
      base_url: 'https://example.invalid',
      temperature: 0,
      vision_enabled: false,
    },
    error_code: null,
    error_message: null,
    input_tokens: 0,
    output_tokens: 0,
    created_by: 'user-1',
    created_at: '2026-12-24T00:00:00Z',
    started_at: null,
    finished_at: null,
  }
}

function pendingAction(): PendingAction {
  return {
    id: 'action-1',
    session_id: 'session-1',
    run_id: 'run-running',
    tool_call_id: 'call-1',
    tool_name: 'create_case',
    args: {},
    args_sha256: 'sha256',
    revision: 1,
    status: 'pending',
    decision_reason: null,
    decided_by: null,
    decided_at: null,
    executed_at: null,
    expires_at: null,
    created_at: '2026-12-24T00:00:00Z',
  }
}

describe('case designer API schema contracts', () => {
  it('exports the public models directly from schema.ts', () => {
    expectTypeOf<AgentSession>().toEqualTypeOf<components['schemas']['AgentSessionInfo']>()
    expectTypeOf<AgentEvent>().toEqualTypeOf<components['schemas']['AgentEventInfo']>()
    expectTypeOf<PendingAction>().toEqualTypeOf<components['schemas']['PendingActionInfo']>()
  })
})

describe('case designer derived status', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('uses the session projection when no run or approval takes precedence', () => {
    const store = useCaseDesignerStore()
    store.session = session({ status: 'completed' })
    store.runs = [run('succeeded')]

    expect(store.displayStatus).toBe('completed')
    expect(store.statusLabel).toBe('已完成')
  })

  it('shows running for an active run and waiting for a pending approval', () => {
    const store = useCaseDesignerStore()
    store.session = session({ status: 'idle' })
    store.runs = [run('running')]

    expect(store.displayStatus).toBe('running')
    expect(store.statusLabel).toBe('运行中')

    store.actions = [pendingAction()]
    expect(store.displayStatus).toBe('waiting_approval')
    expect(store.statusLabel).toBe('等待审批')
  })

  it('prioritises a cancelling run over pending approvals and active runs', () => {
    const store = useCaseDesignerStore()
    store.session = session({ status: 'waiting_approval' })
    store.runs = [run('running'), run('cancelling')]
    store.actions = [pendingAction()]

    expect(store.displayStatus).toBe('cancelling')
    expect(store.statusLabel).toBe('正在打断')
  })
})
