import type { ReactNode } from 'react'

interface ModeBannerProps {
  tone: 'readonly' | 'export' | 'offline'
  children: ReactNode
}

/** Режим пространства или недоступность сети: одна полоса под идентичностью. */
export default function ModeBanner({ tone, children }: ModeBannerProps) {
  return (
    <div
      className={`mode-banner mode-banner--${tone}`}
      role={tone === 'offline' ? 'status' : undefined}
    >
      {children}
    </div>
  )
}
