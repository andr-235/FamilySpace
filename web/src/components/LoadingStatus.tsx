interface LoadingStatusProps {
  active: boolean
}

/**
 * Постоянный live region: место зарезервировано, текст появляется с задержкой
 * 150 мс через CSS, чтобы индикатор не мигал на быстрых ответах. При
 * prefers-reduced-motion задержка отключается в index.css.
 */
export default function LoadingStatus({ active }: LoadingStatusProps) {
  return (
    <p className="loading" role="status">
      {active ? <span className="loading__text">Загрузка…</span> : null}
    </p>
  )
}
