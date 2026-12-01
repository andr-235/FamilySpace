/** Состояние асинхронной загрузки: загрузка, готовое значение или ошибка. */
export type AsyncState<T> =
  | { status: 'loading' }
  | { status: 'ready'; value: T }
  | { status: 'error'; error: unknown }
