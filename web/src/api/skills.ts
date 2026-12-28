import { request, requestBlob } from './http'
import type { components } from './schema'

export type Skill = components['schemas']['SkillInfo']
export type SkillVersion = components['schemas']['SkillVersionInfo']
export type SkillFile = components['schemas']['SkillFile']
export type SkillOrigin = components['schemas']['SkillOrigin']
export type CreateSkillRequest = components['schemas']['CreateSkillRequest']
export type CreateSkillVersionRequest = components['schemas']['CreateSkillVersionRequest']
export type ContentDiff = components['schemas']['ContentDiffInfo']
export type SkillMount = components['schemas']['SkillMountInfo']
export type MountSkillRequest = components['schemas']['MountSkillRequest']
export type SkillMarketEntry = components['schemas']['SkillMarketEntryInfo']
export type SkillMarketVersion = components['schemas']['SkillMarketVersionInfo']
export type SkillDistillationPreview = components['schemas']['SkillDistillationPreview']
export type CreateSkillFromKnowledgeRequest = components['schemas']['CreateSkillFromKnowledgeRequest']

function scoped(path: string, projectId: string, query: Record<string, string | number | undefined> = {}): string {
  const params = new URLSearchParams({ project_id: projectId })
  for (const [key, value] of Object.entries(query)) {
    if (value !== undefined && value !== '') params.set(key, String(value))
  }
  return `${path}?${params.toString()}`
}

export function listSkills(projectId: string, q = '', origin?: SkillOrigin): Promise<Skill[]> {
  const params = new URLSearchParams()
  if (q) params.set('q', q)
  if (origin) params.set('origin', origin)
  const suffix = params.size ? `?${params.toString()}` : ''
  return request<Skill[]>('GET', `/projects/${projectId}/skills${suffix}`)
}

export function createSkill(projectId: string, body: CreateSkillRequest): Promise<SkillVersion> {
  return request<SkillVersion>('POST', `/projects/${projectId}/skills`, { body })
}

export function getSkill(projectId: string, skillId: string, version?: number): Promise<SkillVersion> {
  return request<SkillVersion>('GET', scoped(`/skills/${skillId}`, projectId, { version }))
}

export function listSkillVersions(projectId: string, skillId: string): Promise<SkillVersion[]> {
  return request<SkillVersion[]>('GET', scoped(`/skills/${skillId}/versions`, projectId))
}

export function createSkillVersion(
  projectId: string,
  skillId: string,
  body: CreateSkillVersionRequest,
): Promise<SkillVersion> {
  return request<SkillVersion>('POST', scoped(`/skills/${skillId}/versions`, projectId), { body })
}

export function getSkillVersion(projectId: string, skillId: string, version: number): Promise<SkillVersion> {
  return request<SkillVersion>('GET', scoped(`/skills/${skillId}/versions/${version}`, projectId))
}

export function diffSkillVersions(
  projectId: string,
  skillId: string,
  fromVersion: number,
  toVersion: number,
): Promise<ContentDiff> {
  return request<ContentDiff>(
    'GET',
    scoped(`/skills/${skillId}/diff`, projectId, { from_version: fromVersion, to_version: toVersion }),
  )
}

/** 后端按版本内容返回 text/markdown 或 application/zip，调用方保存真实 Blob。 */
export function downloadSkill(projectId: string, skillId: string, version?: number): Promise<Blob> {
  return requestBlob(scoped(`/skills/${skillId}/download`, projectId, { version }))
}

export function listSkillMounts(projectId: string): Promise<SkillMount[]> {
  return request<SkillMount[]>('GET', `/projects/${projectId}/skill-mounts`)
}

export function mountSkill(projectId: string, body: MountSkillRequest): Promise<SkillMount> {
  return request<SkillMount>('POST', `/projects/${projectId}/skill-mounts`, { body })
}

export function unmountSkill(projectId: string, agentId: string, skillId: string): Promise<void> {
  return request<void>('DELETE', `/projects/${projectId}/skill-mounts/${agentId}/${skillId}`)
}

export function listSkillMarket(projectId: string, q = ''): Promise<SkillMarketEntry[]> {
  const params = new URLSearchParams()
  if (q) params.set('q', q)
  const suffix = params.size ? `?${params.toString()}` : ''
  return request<SkillMarketEntry[]>('GET', `/projects/${projectId}/skill-market${suffix}`)
}

export function getSkillMarketEntry(projectId: string, entryId: string): Promise<SkillMarketEntry> {
  return request<SkillMarketEntry>('GET', scoped(`/skill-market/${entryId}`, projectId))
}

export function getSkillMarketVersion(
  projectId: string,
  entryId: string,
  version: number,
): Promise<SkillMarketVersion> {
  return request<SkillMarketVersion>('GET', scoped(`/skill-market/${entryId}/versions/${version}`, projectId))
}

export function installSkillMarketEntry(projectId: string, entryId: string, version?: number): Promise<Skill> {
  return request<Skill>('POST', scoped(`/skill-market/${entryId}/install`, projectId), {
    body: version === undefined ? {} : { version },
  })
}

export function diffKnowledgeVersions(
  docId: string,
  fromVersion: number,
  toVersion: number,
): Promise<ContentDiff> {
  const params = new URLSearchParams({ from_version: String(fromVersion), to_version: String(toVersion) })
  return request<ContentDiff>('GET', `/knowledge/docs/${docId}/diff?${params.toString()}`)
}

export function previewKnowledgeSkill(docId: string): Promise<SkillDistillationPreview> {
  return request<SkillDistillationPreview>('POST', `/knowledge/docs/${docId}/distill-skill-preview`)
}

export function distillKnowledgeSkill(
  docId: string,
  body: CreateSkillFromKnowledgeRequest,
): Promise<SkillVersion> {
  return request<SkillVersion>('POST', `/knowledge/docs/${docId}/skills`, { body })
}
