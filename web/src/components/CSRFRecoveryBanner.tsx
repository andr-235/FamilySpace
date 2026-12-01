import { useState } from 'react'
import { retrySessionCSRF } from '../api/auth'
import ModeBanner from './ModeBanner'

interface CSRFRecoveryBannerProps {
  message: string
}

/** Восстановление сессионного CSRF без повторного входа. */
export default function CSRFRecoveryBanner({ message }: CSRFRecoveryBannerProps) {
  const [retrying, setRetrying] = useState(false)

  async function handleRetry() {
    if (retrying) return
    setRetrying(true)
    try {
      await retrySessionCSRF()
    } finally {
      setRetrying(false)
    }
  }

  return (
    <ModeBanner tone="readonly">
      {message}{' '}
      <button
        type="button"
        className="mode-banner__action"
        onClick={handleRetry}
        disabled={retrying}
      >
        {retrying ? 'Проверка…' : 'Повторить проверку'}
      </button>
    </ModeBanner>
  )
}
