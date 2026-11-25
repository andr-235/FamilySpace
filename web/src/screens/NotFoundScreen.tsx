import AppLink from '../components/AppLink'

/** Неизвестный клиентский маршрут: без данных и без выдуманных действий. */
export default function NotFoundScreen() {
  return (
    <main className="page page--access">
      <header className="page__header">
        <h1>Страница не найдена</h1>
        <p className="page__lead">Такого адреса в приложении нет.</p>
      </header>
      <p>
        <AppLink to="/">Перейти к пространству</AppLink>
      </p>
    </main>
  )
}
