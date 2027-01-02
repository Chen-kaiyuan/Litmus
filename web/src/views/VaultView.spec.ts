import { flushPromises, mount } from '@vue/test-utils'
import ElementPlus from 'element-plus'
import { createPinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import VaultView from './VaultView.vue'

vi.mock('vue-router', () => ({ useRoute: () => ({ params: { projectId: '1' } }) }))

const mocks = vi.hoisted(() => ({
  listVaultSecrets: vi.fn(),
  listWorkers: vi.fn(),
  listSecurityAudits: vi.fn(),
  listAgentCatalog: vi.fn(),
  injectVaultSecret: vi.fn(),
  rotateWorkerToken: vi.fn(),
}))
vi.mock('@/api/vault', () => ({
  listVaultSecrets: mocks.listVaultSecrets,
  listWorkers: mocks.listWorkers,
  listSecurityAudits: mocks.listSecurityAudits,
  injectVaultSecret: mocks.injectVaultSecret,
  createVaultSecret: vi.fn(),
  updateVaultSecret: vi.fn(),
  deleteVaultSecret: vi.fn(),
  rotateVaultSecret: vi.fn(),
  setVaultGrant: vi.fn(),
  createWorker: vi.fn(),
  setWorkerEnabled: vi.fn(),
  upgradeWorker: vi.fn(),
  rotateWorkerToken: mocks.rotateWorkerToken,
}))
vi.mock('@/api/agents', () => ({ listAgentCatalog: mocks.listAgentCatalog }))

const secret = { id: '1', project_id: '1', name: 'GitLab Token', type: 'bearer', scope: 'private', description: 'CI', target_url_patterns: ['https://api.example.com/v1/*'], masked_value: 'vau…cret', header_name: 'Authorization', version: 1, status: 'active', created_by: '1', rotation_interval_days: 90, rotation_due: false, created_at: '2026-12-28T00:00:00Z', updated_at: '2026-12-28T00:00:00Z' }
const worker = { id: '2', project_id: '1', name: 'worker-a', enabled: true, status: 'online', hostname: 'mac-mini', version: '2.1.0', environment_info: { os: 'darwin' }, capabilities: ['browser'], running_tasks: 1, waiting_tasks: 0, labels: ['macos'], agent_ids: [], upgrade_status: 'idle', upgrade_target_version: '', callback_url: '', created_by: '1', created_at: '2026-12-28T00:00:00Z', updated_at: '2026-12-28T00:00:00Z' }

describe('VaultView', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.listVaultSecrets.mockResolvedValue([secret])
    mocks.listWorkers.mockResolvedValue([worker])
    mocks.listSecurityAudits.mockResolvedValue([{ id: '3', project_id: '1', actor_user_id: '1', action: 'vault.created', resource_type: 'vault_secret', resource_id: '1', request_id: 'r1', details: { version: 1 }, created_at: '2026-12-28T00:00:00Z' }])
    mocks.listAgentCatalog.mockResolvedValue([])
    mocks.injectVaultSecret.mockResolvedValue({ secret_id: '1', version: 1, allowed: true, header_name: 'Authorization' })
    mocks.rotateWorkerToken.mockResolvedValue({ ...worker, registration_token: 'worker-new-token' })
  })

  it('renders the four workbenches and performs a real injection request', async () => {
    const wrapper = mount(VaultView, { global: { plugins: [ElementPlus, createPinia()] } })
    await flushPromises()
    expect(wrapper.text()).toContain('GitLab Token')
    expect(wrapper.text()).not.toContain('vault-test-secret')
    expect(wrapper.text()).toContain('凭据库')
    await wrapper.findAll('button').find((item) => item.text() === '高级功能')!.trigger('click')
    await flushPromises()
    for (const name of ['Worker', '注入测试', '审计']) expect(wrapper.text()).toContain(name)

    await wrapper.find('[role="tab"][aria-controls="pane-workers"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('worker-a')
    await wrapper.find('[role="tab"][aria-controls="pane-audit"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('vault.created')

    await wrapper.find('[role="tab"][aria-controls="pane-injection"]').trigger('click')
    await flushPromises()
    const input = wrapper.find('input[placeholder="https://api.example.com/v1/models"]')
    await input.setValue('https://api.example.com/v1/models')
    const button = wrapper.findAll('button').find((item) => item.text() === '测试注入')
    expect(button).toBeDefined()
    await button!.trigger('click')
    await flushPromises()
    expect(mocks.injectVaultSecret).toHaveBeenCalledWith('1', expect.objectContaining({ target_url: 'https://api.example.com/v1/models', method: 'GET' }))
    expect(wrapper.text()).toContain('响应不包含明文或完整请求头')
  })

  it('rotates a worker token and shows the new value once', async () => {
    const wrapper = mount(VaultView, { global: { plugins: [ElementPlus, createPinia()] } })
    await flushPromises()
    await wrapper.findAll('button').find((item) => item.text() === '高级功能')!.trigger('click')
    await flushPromises()
    const button = wrapper.findAll('button').find((item) => item.text() === '轮换 Token')
    expect(button).toBeDefined()
    await button!.trigger('click')
    await flushPromises()
    expect(mocks.rotateWorkerToken).toHaveBeenCalledWith('2')
    const readonlyValues = wrapper.findAll('input[readonly]').map((input) => (input.element as HTMLInputElement).value)
    expect(readonlyValues).toContain('worker-new-token')
  })
})
