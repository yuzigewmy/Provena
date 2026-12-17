import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { GlobeIcon, MonitorIcon, MoonIcon, SunIcon } from './Icons'
import { t } from './i18n'
import type { WorkbenchLanguage } from './i18n'

const themeKey = 'research-agent.appearance.theme'
const sidebarKey = 'research-agent.appearance.sidebar'
const languageKey = 'research-agent.appearance.language'

export type { WorkbenchLanguage }

type Theme = 'system' | 'light' | 'dark'
const themeOptions: readonly Theme[] = ['system', 'light', 'dark']

const languageLabels: Record<WorkbenchLanguage, string> = {
  'zh-CN': '中文',
  en: 'EN',
}

function storedPreference(key: string) {
  try {
    return localStorage.getItem(key)
  } catch {
    return null
  }
}

function rememberPreference(key: string, value: string) {
  try {
    localStorage.setItem(key, value)
  } catch {
    // Session preference remains active when storage is restricted.
  }
}

export const narrowSidebarQuery = '(max-width: 48rem)'

export function useWorkbenchPreferences() {
  const [theme, setTheme] = useState<Theme>(() => {
    const saved = storedPreference(themeKey)
    return saved === 'light' || saved === 'dark' ? saved : 'system'
  })
  const [isNarrow, setIsNarrow] = useState(() =>
    typeof window !== 'undefined' && window.matchMedia(narrowSidebarQuery).matches,
  )
  const [desktopSidebarHidden, setDesktopSidebarHidden] = useState(() =>
    storedPreference(sidebarKey) === 'hidden',
  )
  const [mobileSidebarOpen, setMobileSidebarOpen] = useState(false)
  const [language, setLanguage] = useState<WorkbenchLanguage>(() => {
    const saved = storedPreference(languageKey)
    return saved === 'en' ? 'en' : 'zh-CN'
  })

  useEffect(() => {
    const mq = window.matchMedia(narrowSidebarQuery)
    function onViewportChange(event: MediaQueryListEvent) {
      setIsNarrow(event.matches)
      setMobileSidebarOpen(false)
    }
    setIsNarrow(mq.matches)
    mq.addEventListener('change', onViewportChange)
    return () => mq.removeEventListener('change', onViewportChange)
  }, [])

  useEffect(() => {
    if (!isNarrow || !mobileSidebarOpen) return
    function onKeyDown(event: KeyboardEvent) {
      if (event.key === 'Escape' && !event.defaultPrevented) {
        event.preventDefault()
        setMobileSidebarOpen(false)
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [isNarrow, mobileSidebarOpen])

  const sidebarHidden = isNarrow ? !mobileSidebarOpen : desktopSidebarHidden

  useLayoutEffect(() => {
    const root = document.documentElement
    const system = window.matchMedia('(prefers-color-scheme: dark)')
    function applyTheme() {
      root.dataset.workbenchTheme = theme === 'system' ? (system.matches ? 'dark' : 'light') : theme
    }
    applyTheme()
    if (theme === 'system') system.addEventListener('change', applyTheme)
    return () => {
      system.removeEventListener('change', applyTheme)
      delete root.dataset.workbenchTheme
    }
  }, [theme])

  useLayoutEffect(() => {
    document.documentElement.lang = language
  }, [language])

  function chooseTheme(next: Theme) {
    setTheme(next)
    rememberPreference(themeKey, next)
  }

  function toggleSidebar() {
    if (isNarrow) {
      setMobileSidebarOpen((open) => !open)
      return
    }
    const next = !desktopSidebarHidden
    setDesktopSidebarHidden(next)
    rememberPreference(sidebarKey, next ? 'hidden' : 'visible')
  }

  function closeSidebarTransient() {
    setMobileSidebarOpen(false)
  }

  function chooseLanguage(next: WorkbenchLanguage) {
    setLanguage(next)
    rememberPreference(languageKey, next)
  }

  return {
    theme,
    chooseTheme,
    sidebarHidden,
    toggleSidebar,
    closeSidebarTransient,
    language,
    chooseLanguage,
  }
}

export function WorkbenchPreferences({
  theme,
  chooseTheme,
  language,
  chooseLanguage,
}: Pick<ReturnType<typeof useWorkbenchPreferences>, 'theme' | 'chooseTheme' | 'language' | 'chooseLanguage'>) {
  const popoverRef = useRef<HTMLDetailsElement>(null)
  const triggerRef = useRef<HTMLElement>(null)
  const [open, setOpen] = useState(false)
  const ThemeGlyph = theme === 'dark' ? MoonIcon : theme === 'light' ? SunIcon : MonitorIcon

  useEffect(() => {
    if (!open) return
    function onPointerDown(event: PointerEvent) {
      if (popoverRef.current && event.target instanceof Node && !popoverRef.current.contains(event.target)) {
        popoverRef.current.open = false
        setOpen(false)
      }
    }
    window.addEventListener('pointerdown', onPointerDown)
    return () => window.removeEventListener('pointerdown', onPointerDown)
  }, [open])

  function closePopover() {
    if (popoverRef.current) popoverRef.current.open = false
    setOpen(false)
  }

  return (
    <details
      className="prefs-popover"
      ref={popoverRef}
      onToggle={(event) => setOpen(event.currentTarget.open)}
      onKeyDown={(event) => {
        if (event.key === 'Escape' && event.currentTarget.open) {
          event.preventDefault()
          closePopover()
          triggerRef.current?.focus()
        }
      }}
    >
      <summary
        ref={triggerRef}
        className="icon-btn prefs-popover-trigger"
        aria-label={t(language, 'prefs.popoverTitle')}
        title={t(language, 'prefs.popoverTitle')}
      >
        <ThemeGlyph size={15} />
      </summary>
      <div className="prefs-popover-card" role="group" aria-label={t(language, 'prefs.popoverTitle')}>
        <div className="prefs-popover-group">
          <span className="prefs-popover-label">
            <ThemeGlyph size={13} />
            <span>{t(language, 'prefs.theme')}</span>
          </span>
          <div className="prefs-segmented" role="group" aria-label={t(language, 'prefs.theme')}>
            {themeOptions.map((value) => (
              <button
                key={value}
                type="button"
                className="prefs-seg-btn"
                aria-pressed={theme === value}
                onClick={() => chooseTheme(value)}
              >
                {t(language, `prefs.theme.${value}`)}
              </button>
            ))}
          </div>
        </div>
        <div className="prefs-popover-group">
          <span className="prefs-popover-label">
            <GlobeIcon size={13} />
            <span>{t(language, 'prefs.language')}</span>
          </span>
          <div className="prefs-segmented" role="group" aria-label={t(language, 'prefs.language')}>
            {(Object.entries(languageLabels) as Array<[WorkbenchLanguage, string]>).map(([value, label]) => (
              <button
                key={value}
                type="button"
                className="prefs-seg-btn"
                aria-pressed={language === value}
                onClick={() => chooseLanguage(value)}
              >
                {label}
              </button>
            ))}
          </div>
        </div>
      </div>
    </details>
  )
}
