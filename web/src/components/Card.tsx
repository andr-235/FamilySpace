import { useId, type ReactNode } from 'react'

interface CardProps {
  title: string
  children: ReactNode
  tone?: 'default' | 'danger'
}

/** Секция страницы: заголовок h2 и hairline-граница вместо тени. */
export default function Card({ title, children, tone = 'default' }: CardProps) {
  const titleId = useId()

  return (
    <section
      className={tone === 'danger' ? 'card card--danger' : 'card'}
      aria-labelledby={titleId}
    >
      <h2 className="card__title" id={titleId}>
        {title}
      </h2>
      {children}
    </section>
  )
}
