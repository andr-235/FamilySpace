import { useId } from 'react'
import type { ServiceStatus } from '../api/status'
import type { ServiceViewState } from '../hooks/useServiceStatus'
import StatusCheckList from './StatusCheckList'

const SERVICE_STATE_LABELS: Record<ServiceStatus['state'], string> = {
  ok: 'Сервис работает',
  degraded: 'Сервис деградировал',
  unreachable: 'Сервис недоступен',
}

interface ServiceStatusPanelProps {
  title: string
  view: ServiceViewState
}

/**
 * Область одного сервиса: состояние, версия, причина отказа и проверки.
 *
 * Текст состояния живёт в постоянном live region `role="status"`, поэтому
 * смена «Проверка состояния…» → результат объявляется скринридером.
 */
export default function ServiceStatusPanel({ title, view }: ServiceStatusPanelProps) {
  const titleId = useId()

  return (
    <section className="service-panel" aria-labelledby={titleId}>
      <h2 className="service-panel__title" id={titleId}>
        {title}
      </h2>

      <p className="service-state" role="status" aria-labelledby={titleId}>
        {view.state === 'loading' ? 'Проверка состояния…' : SERVICE_STATE_LABELS[view.state]}
      </p>

      {view.state !== 'loading' && (
        <>
          {view.version !== null && (
            <p className="service-version">Версия: {view.version}</p>
          )}

          {view.state === 'unreachable' && view.reason !== null && (
            <p className="service-reason">{view.reason}</p>
          )}

          <StatusCheckList checks={view.checks} />
        </>
      )}
    </section>
  )
}
