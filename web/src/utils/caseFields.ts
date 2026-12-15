import { i18n } from '@/i18n'

/** 用例字段名 → 中文标签（冲突/版本 diff 渲染共用；未知字段回退原值） */
export function caseFieldLabel(field: string): string {
  const key = `cases.fields.${field}`
  const label = i18n.global.t(key)
  return label === key ? field : label
}
