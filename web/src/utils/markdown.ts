import DOMPurify from 'dompurify'
import { marked } from 'marked'

// MD 渲染（查看态）：marked 解析 + DOMPurify 消毒，防 XSS；空值返回空串
export function renderMarkdown(source: string | null | undefined): string {
  if (!source) return ''
  const html = marked.parse(source, { async: false, breaks: true, gfm: true }) as string
  return DOMPurify.sanitize(html)
}
