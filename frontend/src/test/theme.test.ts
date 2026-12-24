import { describe, it, expect, beforeEach } from 'vitest'
import { getStoredTheme, applyTheme, toggleTheme } from '../lib/theme'

describe('theme', () => {
  beforeEach(() => {
    localStorage.clear()
    document.documentElement.removeAttribute('data-theme')
  })

  it('defaults to light when no theme is stored', () => {
    expect(getStoredTheme()).toBe('light')
  })

  it('keeps an explicitly saved dark theme', () => {
    localStorage.setItem('theme', 'dark')
    expect(getStoredTheme()).toBe('dark')
  })

  it('applies and stores the theme', () => {
    applyTheme('dark')
    expect(document.documentElement.getAttribute('data-theme')).toBe('dark')
    expect(localStorage.getItem('theme')).toBe('dark')
  })

  it('toggles from the default light theme to dark', () => {
    expect(toggleTheme()).toBe('dark')
    expect(document.documentElement.getAttribute('data-theme')).toBe('dark')
  })
})
