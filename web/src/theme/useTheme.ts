import { ref } from 'vue'

export type Theme = 'light' | 'dark'

const THEME_STORAGE_KEY = 'litmus.theme'

function storedTheme(): Theme {
  return localStorage.getItem(THEME_STORAGE_KEY) === 'dark' ? 'dark' : 'light'
}

function applyTheme(theme: Theme): void {
  document.documentElement.dataset.theme = theme
}

export function useTheme() {
  const theme = ref<Theme>(storedTheme())
  applyTheme(theme.value)

  function setTheme(value: Theme): void {
    theme.value = value
    applyTheme(value)
    localStorage.setItem(THEME_STORAGE_KEY, value)
  }

  return { theme, setTheme }
}
