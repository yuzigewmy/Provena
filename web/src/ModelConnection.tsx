import { useEffect, useState } from 'react'
import type { ExecutorRole } from './executorApi'
import { t, useLocale } from './i18n'
import { CCSwitchControlPlane } from './CCSwitchControlPlane'
import './model-connection.css'

export interface ModelConnectionProps {
  targetRole?: ExecutorRole
  targetProjectId?: string | null
  targetProjectTitle?: string
  forceOpen?: boolean
  onResumeCaller?: () => void
  onReadinessChanged?: () => void
}

export function ModelConnection({
  targetRole,
  targetProjectId,
  targetProjectTitle,
  forceOpen = false,
  onResumeCaller,
  onReadinessChanged,
}: ModelConnectionProps = {}) {
  const locale = useLocale()
  const [open, setOpen] = useState(forceOpen)

  useEffect(() => {
    if (forceOpen) setOpen(true)
  }, [forceOpen, targetRole, targetProjectId])

  return <details className="model-connection" open={open} onToggle={(event) => {
    if (event.target === event.currentTarget) setOpen(event.currentTarget.open)
  }}>
    <summary>{t(locale, 'section.modelConnection')}</summary>
    {open && (
      <div className="model-connection-body">
        <CCSwitchControlPlane
          targetRole={targetRole}
          targetProjectId={targetProjectId}
          targetProjectTitle={targetProjectTitle}
          onResumeCaller={onResumeCaller}
          onReadinessChanged={onReadinessChanged}
        />
      </div>
    )}
  </details>
}
