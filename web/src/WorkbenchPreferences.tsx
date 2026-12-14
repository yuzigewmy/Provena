import { useEffect, useId, useLayoutEffect, useState } from 'react'
import { GlobeIcon, MeteorIcon, MonitorIcon, MoonIcon, SunIcon } from './Icons'
import { t } from './i18n'
import type { WorkbenchLanguage } from './i18n'

const themeKey = 'research-agent.appearance.theme'
const sidebarKey = 'research-agent.appearance.sidebar'
const languageKey = 'research-agent.appearance.language'
const meteorKey = 'research-agent.appearance.meteors'

export type { WorkbenchLanguage }

type Theme = 'system' | 'light' | 'dark'
const themeOptions: readonly Theme[] = ['system', 'light', 'dark']

const languageLabels: Record<WorkbenchLanguage, string> = {
  'zh-CN': '简体中文',
  en: 'English',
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
    // The current page still uses the selected preference.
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
  // Default decorative meteor animation to off for distraction-free clinical writing; users may opt in anytime.
  const [meteors, setMeteors] = useState(() => storedPreference(meteorKey) === 'on')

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

  function toggleMeteors() {
    const next = !meteors
    setMeteors(next)
    rememberPreference(meteorKey, next ? 'on' : 'off')
  }

  return { theme, chooseTheme, sidebarHidden, toggleSidebar, closeSidebarTransient, language, chooseLanguage, meteors, toggleMeteors }
}

export function WorkbenchPreferences({ theme, chooseTheme, language, chooseLanguage, meteors, toggleMeteors }: Pick<
  ReturnType<typeof useWorkbenchPreferences>,
  'theme' | 'chooseTheme' | 'language' | 'chooseLanguage' | 'meteors' | 'toggleMeteors'
>) {
  const themeId = useId()
  const langId = useId()
  const ThemeGlyph = theme === 'dark' ? MoonIcon : theme === 'light' ? SunIcon : MonitorIcon
  const meteorLabel = t(language, meteors ? 'prefs.meteorOff' : 'prefs.meteorOn')

  return (
    <div className="workbench-preferences">
      <button
        type="button"
        className="icon-btn meteor-toggle"
        aria-pressed={meteors}
        aria-label={meteorLabel}
        title={meteorLabel}
        onClick={toggleMeteors}
      >
        <MeteorIcon size={16} />
      </button>
      <div className="workbench-theme">
        <ThemeGlyph size={15} />
        <label htmlFor={themeId}>{t(language, 'prefs.theme')}</label>
        <select id={themeId} aria-label={t(language, 'prefs.theme')} value={theme}
          onChange={event => chooseTheme(event.currentTarget.value as Theme)}>
          {themeOptions.map((value) => <option key={value} value={value}>{t(language, `prefs.theme.${value}`)}</option>)}
        </select>
      </div>
      <div className="workbench-theme">
        <GlobeIcon size={15} />
        <label htmlFor={langId}>{t(language, 'prefs.language')}</label>
        <select id={langId} aria-label={t(language, 'prefs.language')} value={language}
          onChange={event => chooseLanguage(event.currentTarget.value as WorkbenchLanguage)}>
          {Object.entries(languageLabels).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
        </select>
      </div>
    </div>
  )
}
