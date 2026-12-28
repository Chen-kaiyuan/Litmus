import { beforeEach, describe, expect, it, vi } from 'vitest'

import { request, requestBlob } from './http'
import {
  createSkillVersion,
  diffKnowledgeVersions,
  diffSkillVersions,
  distillKnowledgeSkill,
  downloadSkill,
  getSkillMarketEntry,
  installSkillMarketEntry,
  listSkillMounts,
  listSkills,
  mountSkill,
  previewKnowledgeSkill,
  unmountSkill,
} from './skills'

vi.mock('./http', () => ({ request: vi.fn(), requestBlob: vi.fn() }))

describe('skills API', () => {
  beforeEach(() => {
    vi.mocked(request).mockReset()
    vi.mocked(requestBlob).mockReset()
  })

  it('uses stable IDs, explicit project scope and immutable version paths', async () => {
    vi.mocked(request).mockResolvedValue([])
    await listSkills('project-1', 'review')
    expect(request).toHaveBeenCalledWith('GET', '/projects/project-1/skills?q=review')

    vi.mocked(request).mockResolvedValue({ version: 2 })
    await createSkillVersion('project-1', 'skill-9', { content_md: '# v2' })
    expect(request).toHaveBeenCalledWith('POST', '/skills/skill-9/versions?project_id=project-1', {
      body: { content_md: '# v2' },
    })

    await diffSkillVersions('project-1', 'skill-9', 1, 2)
    expect(request).toHaveBeenCalledWith('GET', '/skills/skill-9/diff?project_id=project-1&from_version=1&to_version=2')
  })

  it('downloads the real markdown or zip blob exposed by the backend', async () => {
    vi.mocked(requestBlob).mockResolvedValue(new Blob(['# skill']))
    await downloadSkill('project-1', 'skill-9', 1)
    expect(requestBlob).toHaveBeenCalledWith('/skills/skill-9/download?project_id=project-1&version=1')
  })

  it('supports mounts, market install and knowledge distillation', async () => {
    vi.mocked(request).mockResolvedValue({})
    await listSkillMounts('project-1')
    expect(request).toHaveBeenCalledWith('GET', '/projects/project-1/skill-mounts')
    await mountSkill('project-1', { agent_id: 'agent-2', skill_id: 'skill-9' })
    expect(request).toHaveBeenCalledWith('POST', '/projects/project-1/skill-mounts', {
      body: { agent_id: 'agent-2', skill_id: 'skill-9' },
    })
    await unmountSkill('project-1', 'agent-2', 'skill-9')
    expect(request).toHaveBeenCalledWith('DELETE', '/projects/project-1/skill-mounts/agent-2/skill-9')

    await getSkillMarketEntry('project-1', 'entry-4')
    expect(request).toHaveBeenCalledWith('GET', '/skill-market/entry-4?project_id=project-1')
    await installSkillMarketEntry('project-1', 'entry-4', 2)
    expect(request).toHaveBeenCalledWith('POST', '/skill-market/entry-4/install?project_id=project-1', {
      body: { version: 2 },
    })

    await previewKnowledgeSkill('doc-5')
    expect(request).toHaveBeenCalledWith('POST', '/knowledge/docs/doc-5/distill-skill-preview')
    await distillKnowledgeSkill('doc-5', { name: 'Review Skill', content_md: '# Review' })
    expect(request).toHaveBeenCalledWith('POST', '/knowledge/docs/doc-5/skills', {
      body: { name: 'Review Skill', content_md: '# Review' },
    })
    await diffKnowledgeVersions('doc-5', 1, 3)
    expect(request).toHaveBeenCalledWith('GET', '/knowledge/docs/doc-5/diff?from_version=1&to_version=3')
  })
})
