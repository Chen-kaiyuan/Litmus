import { createApp, nextTick, type App } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { decideCaseDraft } from '@/api/caseDesigner'
import type { CaseDraft, PendingAction } from '@/api/caseDesigner'

import CaseDraftReview from './CaseDraftReview.vue'

vi.mock('@/api/caseDesigner', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/caseDesigner')>()
  return { ...actual, decideCaseDraft: vi.fn() }
})

const mounted: Array<{ app: App; container: HTMLElement }> = []

function action(id: string, overrides: Partial<PendingAction> = {}): PendingAction {
  return {
    id,
    session_id: 'session-1',
    run_id: 'run-1',
    tool_call_id: `call-${id}`,
    tool_name: 'create_case',
    args: {},
    args_sha256: `${id}-original-sha256`,
    revision: 1,
    status: 'pending',
    decision_reason: null,
    decided_by: null,
    decided_at: null,
    executed_at: null,
    expires_at: null,
    created_at: '2026-12-24T00:00:00Z',
    ...overrides,
  }
}

function draftOne(overrides: Partial<PendingAction> = {}): CaseDraft {
  const draft = {
    module_id: 'module-1',
    title: '登录失败后锁定账号',
    precondition: '已注册用户',
    priority: 'P1' as const,
    tags: ['登录', '安全'],
    requirement: 'REQ-1',
    steps: [{ no: 1, step: '连续输错密码', expected: '账号被锁定' }],
  }
  return {
    action: action('1', { args: draft, ...overrides }),
    draft,
    case_id: null,
    case_no: null,
  }
}

function draftTwo(overrides: Partial<PendingAction> = {}): CaseDraft {
  const draft = {
    module_id: 'module-2',
    title: '退出后清理会话',
    priority: 'P2' as const,
    steps: [
      { no: 1, step: '退出登录', expected: '返回登录页' },
      { no: 2, step: '访问原页面', expected: '要求重新登录' },
    ],
  }
  return {
    action: action('2', { args: draft, ...overrides }),
    draft,
    case_id: null,
    case_no: null,
  }
}

async function flush(): Promise<void> {
  for (let index = 0; index < 6; index += 1) {
    await Promise.resolve()
    await nextTick()
  }
}

function mountReview(drafts: CaseDraft[], planApproved: boolean): HTMLElement {
  const container = document.createElement('div')
  document.body.appendChild(container)
  const app = createApp(CaseDraftReview, { drafts, planApproved })
  app.mount(container)
  mounted.push({ app, container })
  return container
}

function draftCard(root: ParentNode, sha: string): HTMLElement {
  const card = Array.from(root.querySelectorAll<HTMLElement>('.case-draft'))
    .find((item) => item.textContent?.includes(sha))
  if (!card) throw new Error(`缺少草稿 ${sha}`)
  return card
}

describe('CaseDraftReview 独立审批', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  afterEach(() => {
    for (const { app, container } of mounted) {
      app.unmount()
      container.remove()
    }
    mounted.length = 0
  })

  it('一个响应的两条 create_case 只批准第二条，第一条仍待审批且第二条显示原 SHA', async () => {
    const first = draftOne()
    const second = draftTwo()
    vi.mocked(decideCaseDraft).mockResolvedValue({
      ...second,
      action: { ...second.action, status: 'approved' },
    })
    const container = mountReview([first, second], true)
    const secondCard = draftCard(container, second.action.args_sha256)

    secondCard.querySelector<HTMLButtonElement>('button.approve-action')!
      .dispatchEvent(new MouseEvent('click', { bubbles: true }))
    await flush()

    expect(decideCaseDraft).toHaveBeenCalledTimes(1)
    expect(decideCaseDraft).toHaveBeenCalledWith('2', {
      revision: 1,
      args_sha256: second.action.args_sha256,
      decision: 'approved',
      reason: '',
    })
    expect(draftCard(container, first.action.args_sha256).textContent).toContain('待审批')
    expect(draftCard(container, second.action.args_sha256).textContent).toContain(second.action.args_sha256)
    expect(container.textContent).toContain('2 个步骤')
  })

  it('计划未批准时不显示任何用例写操作，但保留草稿参数与 revision 摘要', () => {
    const first = draftOne()
    const second = draftTwo()
    const container = mountReview([first, second], false)

    expect(container.querySelectorAll('.case-draft')).toHaveLength(2)
    expect(container.querySelector('.approve-action')).toBeNull()
    expect(container.querySelector('.reject-action')).toBeNull()
    expect(container.querySelector('.revise-action')).toBeNull()
    expect(container.textContent).toContain('计划批准后')
    expect(container.textContent).toContain('revision 1')
    expect(container.textContent).toContain(first.draft.title)
  })

  it('已批准、expired 与 superseded revision 均只读且不可执行', () => {
    const approved = draftOne({ status: 'approved' })
    const expired = draftTwo({ id: 'expired', status: 'expired', revision: 2 })
    const superseded = draftTwo({ id: 'superseded', status: 'superseded', revision: 3 })
    const container = mountReview([approved, expired, superseded], true)

    expect(container.textContent).toContain('已批准')
    expect(container.textContent).toContain('已超时')
    expect(container.textContent).toContain('superseded')
    expect(container.querySelector('.case-draft--superseded .approve-action')).toBeNull()
    expect(container.querySelector('.case-draft--expired .approve-action')).toBeNull()
    expect(container.querySelector('.case-draft--approved .approve-action')).toBeNull()
    expect(container.querySelectorAll('input, textarea')).toHaveLength(0)
  })
})
