import { CHAT_STATUS_URL, CORE_STATUS_URL } from '../api/status'
import { useServiceStatus } from '../hooks/useServiceStatus'
import ServiceStatusPanel from './ServiceStatusPanel'

/** Экран состояния: собирает заголовок и две независимые области сервисов. */
export default function SystemStatus() {
  const coreApi = useServiceStatus(CORE_STATUS_URL)
  const chat = useServiceStatus(CHAT_STATUS_URL)

  return (
    <main className="app">
      <header className="app-header">
        <h1>FamilySpace</h1>
        <p className="app-subtitle">Состояние системы</p>
      </header>

      <div className="service-grid">
        <ServiceStatusPanel title="Core API" view={coreApi} />
        <ServiceStatusPanel title="Chat" view={chat} />
      </div>
    </main>
  )
}
