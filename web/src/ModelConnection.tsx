import { useState } from 'react'
import { t, useLocale } from './i18n'
import { CCSwitchControlPlane } from './CCSwitchControlPlane'
import './model-connection.css'

export function ModelConnection() {
  const locale = useLocale()
  const [open, setOpen] = useState(false)
  return <details className="model-connection" onToggle={(event) => {
    if (event.target === event.currentTarget) setOpen(event.currentTarget.open)
  }}>
    <summary>{t(locale, 'section.modelConnection')}</summary>
    {open && <div className="model-connection-body"><CCSwitchControlPlane /></div>}
  </details>
}
