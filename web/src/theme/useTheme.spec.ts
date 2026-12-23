/// <reference types="node" />

import { readFileSync } from 'node:fs'
import { beforeEach, describe, expect, it } from 'vitest'

import { useTheme } from './useTheme'

const styles = readFileSync('src/style.css', 'utf8')

describe('useTheme', () => {
  beforeEach(() => {
    localStorage.clear()
    document.documentElement.removeAttribute('data-theme')
  })

  it('defaults to light when no theme is stored', () => {
    const { theme } = useTheme()

    expect(theme.value).toBe('light')
    expect(document.documentElement.dataset.theme).toBe('light')
  })

  it('restores a persisted dark theme', () => {
    localStorage.setItem('litmus.theme', 'dark')

    const { theme } = useTheme()

    expect(theme.value).toBe('dark')
    expect(document.documentElement.dataset.theme).toBe('dark')
  })

  it('persists explicit dark and light selections', () => {
    const { theme, setTheme } = useTheme()

    setTheme('dark')
    expect(theme.value).toBe('dark')
    expect(localStorage.getItem('litmus.theme')).toBe('dark')
    expect(document.documentElement.dataset.theme).toBe('dark')

    setTheme('light')
    expect(theme.value).toBe('light')
    expect(localStorage.getItem('litmus.theme')).toBe('light')
    expect(document.documentElement.dataset.theme).toBe('light')
  })

  it('keeps V1 white surfaces readable while Case Designer opts into dark tokens', () => {
    const root = styles.match(/:root\s*\{([^}]*)\}/s)?.[1] ?? ''
    const body = styles.match(/body\s*\{([^}]*)\}/s)?.[1] ?? ''
    const link = styles.match(/(?<![.\w-])a\s*\{([^}]*)\}/s)?.[1] ?? ''
    const caseDesigner = styles.match(/\.case-designer\s*\{([^}]*)\}/s)?.[1] ?? ''
    const caseDesignerLink = styles.match(/\.case-designer a\s*\{([^}]*)\}/s)?.[1] ?? ''

    expect(body).toContain('background: var(--litmus-v1-bg)')
    expect(body).toContain('color: var(--litmus-v1-text)')
    expect(root).toContain('--el-text-color-primary: var(--litmus-v1-text)')
    for (const color of ['primary', 'success', 'warning', 'danger', 'error']) {
      const v1Color = color === 'error' ? 'danger' : color
      expect(root).toContain(`--el-color-${color}: var(--litmus-v1-${v1Color})`)
      expect(caseDesigner).toContain(`--el-color-${color}: var(--litmus-${v1Color})`)
    }
    expect(link).toContain('color: var(--litmus-v1-primary)')
    expect(caseDesignerLink).toContain('color: var(--litmus-primary)')
    expect(caseDesigner).toContain('background: var(--litmus-bg)')
    expect(caseDesigner).toContain('color: var(--litmus-text)')
    expect(caseDesigner).toContain('--el-text-color-primary: var(--litmus-text)')
  })
})
