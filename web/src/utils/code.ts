import type {
  CodeAnalysisStatus,
  CodeFinding,
  CodeFindingSeverity,
  DefectPriority,
  DefectSeverity,
  DimensionSnapshot,
} from '@/api/types'

// AI 代码分析（M7）展示层纯函数：状态/严重级 → el-tag 样式映射、维度快照展示文案、
// 问题清单 → 缺陷草稿预填。抽纯函数便于单测（code.spec.ts）。

export const CODE_ANALYSIS_STATUSES: CodeAnalysisStatus[] = ['pending', 'running', 'done', 'failed']

export const CODE_FINDING_SEVERITIES: CodeFindingSeverity[] = ['P0', 'P1', 'P2', 'P3']

/** 分析状态 → el-tag 类型（pending 灰 info / running 蓝 primary / done 绿 success / failed 红 danger） */
export function analysisStatusTagType(
  status: CodeAnalysisStatus,
): 'primary' | 'success' | 'info' | 'danger' {
  if (status === 'running') return 'primary'
  if (status === 'done') return 'success'
  if (status === 'failed') return 'danger'
  return 'info'
}

/** 问题严重级 → el-tag 样式（P0 红 danger / P1 橙 warning 实底 / P2 黄 warning 浅底 / P3 灰 info） */
export function findingSeverityTag(
  severity: CodeFindingSeverity,
): { type: 'danger' | 'warning' | 'info'; effect: 'dark' | 'plain' } {
  if (severity === 'P0') return { type: 'danger', effect: 'dark' }
  if (severity === 'P1') return { type: 'warning', effect: 'dark' }
  if (severity === 'P2') return { type: 'warning', effect: 'plain' }
  return { type: 'info', effect: 'plain' }
}

/** 问题严重级 → 缺陷 severity 映射（P0→S0 / P1→S1 / P2→S2 / P3→S3） */
export function severityToDefect(severity: CodeFindingSeverity): DefectSeverity {
  if (severity === 'P0') return 'S0'
  if (severity === 'P1') return 'S1'
  if (severity === 'P2') return 'S2'
  return 'S3'
}

/** findings → 各严重级计数（P0~P3 全量计数，无问题全 0） */
export function severityCounts(findings: CodeFinding[]): Record<CodeFindingSeverity, number> {
  const counts: Record<CodeFindingSeverity, number> = { P0: 0, P1: 0, P2: 0, P3: 0 }
  for (const f of findings) {
    if (f.severity in counts) counts[f.severity]++
  }
  return counts
}

/** findings → 严重级计数标签数组（P0~P3 顺序固定，供列表/报告页 v-for 渲染） */
export function severityCountTags(
  findings: CodeFinding[],
): Array<{ severity: CodeFindingSeverity; count: number }> {
  const counts = severityCounts(findings)
  return CODE_FINDING_SEVERITIES.map((severity) => ({ severity, count: counts[severity] }))
}

/** 维度快照 → 展示文案（有值「label: value」，无值「label」） */
export function dimensionLabel(d: DimensionSnapshot): string {
  return d.value ? `${d.label}: ${d.value}` : d.label
}

/** 缺陷 title 上限（后端 CreateDefectRequest.title maxLength 256） */
const DEFECT_TITLE_MAX = 256

/** 问题一键转缺陷的预填请求体（标题截断到校验上限内；severity 映射 S0~S3、
 *  priority 沿用 P0~P3 同形值；description 为 markdown——含类别/位置/描述/建议/报告链接） */
export function buildDefectDraftFromFinding(input: {
  finding: CodeFinding
  projectId: string
  analysisId: string
  mrIid: number
  mrTitle: string
}): { title: string; severity: DefectSeverity; priority: DefectPriority; description: string } {
  const { finding, projectId, analysisId, mrIid, mrTitle } = input
  const fullTitle = `[代码分析] ${finding.file}:${finding.line} ${finding.title}`
  const title =
    fullTitle.length > DEFECT_TITLE_MAX ? `${fullTitle.slice(0, DEFECT_TITLE_MAX - 1)}…` : fullTitle
  const reportUrl = `${window.location.origin}/projects/${projectId}/code/reports/${analysisId}`
  const location = finding.line > 0 ? `${finding.file}:${finding.line}` : finding.file
  const description = [
    `> 来源：AI 代码分析 · MR !${mrIid}${mrTitle ? `「${mrTitle}」` : ''}`,
    `> 报告：[查看完整报告](${reportUrl})`,
    '',
    `**类别**：${finding.category}`,
    `**位置**：${location}`,
    '',
    '## 问题描述',
    finding.description,
    '',
    '## 修复建议',
    finding.suggestion,
  ].join('\n')
  // priority 枚举与严重级同形（P0~P3），直接沿用
  return { title, severity: severityToDefect(finding.severity), priority: finding.severity, description }
}
