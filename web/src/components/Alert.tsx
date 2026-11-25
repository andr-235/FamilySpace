import type { ReactNode } from 'react'

type Tone = 'error' | 'warning' | 'info' | 'success'

interface AlertProps {
  tone: Tone
  children: ReactNode
}

/**
 * Встроенное сообщение. Ошибки объявляются как alert, остальные — как status:
 * тост или модальное окно для этого не используются.
 */
export default function Alert({ tone, children }: AlertProps) {
  return (
    <div
      className={`alert alert--${tone}`}
      role={tone === 'error' ? 'alert' : 'status'}
    >
      {children}
    </div>
  )
}
