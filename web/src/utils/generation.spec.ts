import { describe, expect, it } from 'vitest'

import { generationStatusTagType } from './generation'

describe('generationStatusTagType（AI 生成会话状态颜色）', () => {
  it.each([
    ['plan_review', 'primary'],
    ['cases_review', 'warning'],
    ['adopted', 'success'],
    ['failed', 'danger'],
    ['draft', 'info'],
    ['generating', 'info'],
  ] as const)('%s → %s', (status, expected) => {
    expect(generationStatusTagType(status)).toBe(expected)
  })
})
