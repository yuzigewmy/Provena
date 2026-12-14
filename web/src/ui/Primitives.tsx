import type { ReactNode } from 'react'
import { formatLocaleDate, t, useLocale } from '../i18n'

export function ProjectDate({ value, withTime = false }: { value: string; withTime?: boolean }) {
  const locale = useLocale()
  return <time dateTime={value}>{formatLocaleDate(locale, value, withTime ? 'short' : false)}</time>
}

export function LoadingState({ message }: { message: string }) {
  return (
    <div className="loading-state" role="status">
      <p>{message}</p>
      <div className="loading-lines" aria-hidden="true"><span /><span /></div>
    </div>
  )
}

export function RequestError({ message, onRetry }: { message: string; onRetry: () => void }) {
  const locale = useLocale()
  return (
    <div className="request-error">
      <p role="alert">{message}</p>
      <button className="button outline" type="button" onClick={onRetry}>{t(locale, 'details.retry')}</button>
    </div>
  )
}

export function Callout({
  tone = 'info',
  role,
  ariaLabel,
  children,
  actions,
}: {
  tone?: 'info' | 'warn' | 'error'
  role?: 'status' | 'alert' | 'region'
  ariaLabel?: string
  children: ReactNode
  actions?: ReactNode
}) {
  const cls = tone === 'warn'
    ? 'workflow-bridge-banner warn'
    : tone === 'error'
      ? 'workflow-bridge-banner error'
      : 'workflow-bridge-banner'
  return (
    <div className={cls} role={role} aria-label={ariaLabel}>
      <div className="workflow-bridge-copy">{children}</div>
      {actions && <div className="workflow-actions">{actions}</div>}
    </div>
  )
}

export function ActionRow({ children, className }: { children: ReactNode; className?: string }) {
  return <div className={className ? `ui-action-row ${className}` : 'ui-action-row'}>{children}</div>
}
