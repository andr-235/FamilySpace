import type { CheckState, StatusCheck } from '../api/status'

const CHECK_STATE_LABELS: Record<CheckState, string> = {
  ok: 'пройдена',
  failed: 'не пройдена',
  not_integrated: 'не интегрирована',
}

interface StatusCheckListProps {
  checks: StatusCheck[]
}

/** Список проверок сервиса; пустой список не рендерится. */
export default function StatusCheckList({ checks }: StatusCheckListProps) {
  if (checks.length === 0) {
    return null
  }

  return (
    <ul className="service-checks">
      {checks.map((check, index) => (
        <li className="service-check" key={`${check.name}-${index}`}>
          {check.name}: {CHECK_STATE_LABELS[check.state]}
          {check.detail !== null ? ` — ${check.detail}` : null}
        </li>
      ))}
    </ul>
  )
}
