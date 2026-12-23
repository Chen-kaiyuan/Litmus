import { beforeEach, describe, expect, it } from 'vitest'

import { useTheme } from './useTheme'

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
})
