import type { DeletionRecord } from '../api/space.types'
import { formatDateTime } from '../format'
import type { AsyncState } from '../hooks/asyncState'
import ModeBanner from './ModeBanner'

interface PendingDeletionBannerProps {
  state: AsyncState<DeletionRecord>
}

/** Полоса режима только для чтения с датой очистки пространства. */
export default function PendingDeletionBanner({ state }: PendingDeletionBannerProps) {
  let text = 'Только чтение. Дата очистки загружается.'
  if (state.status === 'ready') {
    text =
      state.value.purgeEffectiveAt === null
        ? 'Только чтение. Дата очистки ещё не назначена.'
        : `Только чтение. Очистка ${formatDateTime(state.value.purgeEffectiveAt)}.`
  } else if (state.status === 'error') {
    text = 'Только чтение. Дату очистки получить не удалось.'
  }

  return <ModeBanner tone="readonly">{text}</ModeBanner>
}
