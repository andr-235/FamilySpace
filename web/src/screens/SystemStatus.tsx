import { CHAT_STATUS_URL, CORE_STATUS_URL } from '../api/status'
import ServiceStatusPanel from '../components/ServiceStatusPanel'
import { useServiceStatus } from '../hooks/useServiceStatus'

/** Экран состояния: собирает заголовок и две независимые области сервисов. */
export default function SystemStatus() {
  const coreApi = useServiceStatus(CORE_STATUS_URL)
  const chat = useServiceStatus(CHAT_STATUS_URL)

  return (
    <main className="page">
      <header className="page__header">
        <h1>FamilySpace</h1>
        <p className="page__lead">Состояние системы</p>
      </header>

      <div className="service-grid">
        <ServiceStatusPanel title="Core API" view={coreApi} />
        <ServiceStatusPanel title="Chat" view={chat} />
      </div>
    </main>
  )
}
