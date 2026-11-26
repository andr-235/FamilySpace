// Браузерный сценарий раздела 12: интерфейс доступа и состава пространства.
//
// Проверяются только заявленные в разделе 12 изменения UI: доступность
// действий состава, восстановление CSRF после F5, вторая вкладка, исключение
// участника, export_only и отсутствие секретов в браузерных хранилищах.
// Полные наборы прошлых разделов в репозитории отсутствуют и не переиспользуются.
//
// Сценарий не поднимает окружение сам: его запускает
// `go run ./tools/cmd/e2e -mode ui`, который создаёт изолированный проект
// Compose со сгенерированными секретами и удаляет его после прогона.
//
// Переменные окружения:
//   UI_BASE       обязательный базовый URL изолированного gateway
//   UI_ARTIFACTS  необязательный каталог для снимков экрана
//   PLAYWRIGHT_MODULE  необязательный путь к модулю playwright
//
// Учётные данные и имена генерируются на каждый прогон: реальные данные не
// используются, секреты в вывод не попадают.

const path = require('node:path')
const crypto = require('node:crypto')

function loadPlaywright() {
  const candidates = []
  if (process.env.PLAYWRIGHT_MODULE) candidates.push(process.env.PLAYWRIGHT_MODULE)
  candidates.push('playwright')
  candidates.push(path.resolve(__dirname, '..', '..', 'web', 'node_modules', 'playwright'))
  for (const candidate of candidates) {
    try {
      return require(candidate)
    } catch (error) {
      if (error && error.code !== 'MODULE_NOT_FOUND') throw error
    }
  }
  throw new Error(
    'Playwright не найден. Установите пакет (npm i -g playwright && npx playwright install chromium) ' +
      'или задайте PLAYWRIGHT_MODULE=<путь к модулю>.',
  )
}

const { chromium } = loadPlaywright()

const BASE = process.env.UI_BASE
if (!BASE) {
  console.log('FAIL не задан UI_BASE: сценарий запускается через go run ./tools/cmd/e2e -mode ui')
  process.exit(2)
}
const ARTIFACTS = process.env.UI_ARTIFACTS || ''

const suffix = crypto.randomBytes(4).toString('hex')
const OWNER = { login: `owner-ui-${suffix}`, name: 'Владелец UI', password: crypto.randomBytes(18).toString('base64url') }
const MEMBER = { login: `member-ui-${suffix}`, name: 'Участник UI', password: crypto.randomBytes(18).toString('base64url') }

let passed = 0
let failed = 0

function check(name, condition, detail) {
  if (condition) {
    passed += 1
    console.log(`PASS ${name}`)
    return
  }
  failed += 1
  console.log(`FAIL ${name}${detail === undefined ? '' : ` — ${detail}`}`)
}

async function shot(page, name) {
  if (!ARTIFACTS) return
  await page.screenshot({ path: path.join(ARTIFACTS, `${name}.png`), fullPage: true })
}

async function visible(page, name) {
  return (await page.getByRole('button', { name, exact: false }).count()) > 0
}

async function storageReport(page) {
  return page.evaluate(async () => {
    const local = Object.keys(localStorage)
    const session = Object.keys(sessionStorage)
    let databases = []
    try {
      databases = (await indexedDB.databases()).map((item) => item.name ?? '')
    } catch {
      databases = []
    }
    const cacheNames = 'caches' in window ? await caches.keys() : []
    const cached = []
    for (const name of cacheNames) {
      const cache = await caches.open(name)
      for (const request of await cache.keys()) cached.push(request.url)
    }
    return { local, session, databases, cacheNames, cached }
  })
}

async function main() {
  const browser = await chromium.launch()
  const ownerContext = await browser.newContext({ viewport: { width: 1280, height: 900 } })
  const owner = await ownerContext.newPage()

  // 1. Первоначальная настройка на чистом пространстве.
  await owner.goto(`${BASE}/`)
  await owner.getByRole('heading', { name: 'Первоначальная настройка' }).waitFor({ timeout: 30000 })
  check('1 setup: мастер открыт', true)
  await owner.getByLabel('Логин').fill(OWNER.login)
  await owner.getByLabel('Имя').fill(OWNER.name)
  await owner.getByLabel('Пароль', { exact: true }).fill(OWNER.password)
  await owner.getByLabel('Повтор пароля').fill(OWNER.password)
  await owner.getByRole('button', { name: 'Создать пространство' }).click()
  await owner.getByRole('heading', { name: 'Пространство создано' }).waitFor({ timeout: 30000 })
  const ownerCodes = await owner.getByRole('list', { name: 'Резервные коды' }).locator('li').count()
  check('1 setup: 10 резервных кодов', ownerCodes === 10, `кодов: ${ownerCodes}`)
  await shot(owner, '01-setup-codes')
  await owner.getByRole('button', { name: 'Перейти в пространство' }).click()
  await owner.getByRole('heading', { name: 'Семейное пространство' }).waitFor({ timeout: 30000 })
  check('1 setup: вход владельца выполнен', true)

  // 2. F5 не требует повторного входа; CSRF восстанавливается маршрутом сессии.
  await owner.reload()
  await owner.getByRole('heading', { name: 'Семейное пространство' }).waitFor({ timeout: 30000 })
  check('2 F5: владелец остаётся в сессии', (await owner.getByRole('heading', { name: 'Вход' }).count()) === 0)

  // 3. Свободное второе место: создание приглашения доступно.
  await owner.goto(`${BASE}/space`)
  await owner.getByRole('heading', { name: 'Управление пространством' }).waitFor({ timeout: 30000 })
  await owner.getByRole('button', { name: 'Создать приглашение' }).waitFor({ timeout: 30000 })
  check('3 состав: создание приглашения доступно при свободном месте', true)
  check(
    '3 состав: передача владения недоступна без второго участника',
    (await owner.getByText('Передача владения доступна после подключения второго участника.').count()) === 1 &&
      (await owner.getByRole('button', { name: 'Передать владение' }).count()) === 0,
  )
  await shot(owner, '02-space-free-slot')

  // 4. Приглашение создаётся после F5, то есть CSRF действительно восстановлен.
  await owner.getByRole('button', { name: 'Создать приглашение' }).click()
  await owner.locator('.invitation__link').waitFor({ timeout: 30000 })
  const link = (await owner.locator('.invitation__link').innerText()).trim()
  const token = link.includes('#token=') ? link.split('#token=')[1] : ''
  check('4 приглашение создано после F5 (CSRF восстановлен)', token.length === 43, `токен длиной ${token.length}`)
  check(
    '4 ссылка приглашения содержит fragment',
    link.startsWith(`${BASE}/invite#token=`),
    'ссылка не начинается с /invite#token=',
  )

  // 5. Второй контекст открывает ссылку; токен стирается из адресной строки.
  const memberContext = await browser.newContext({ viewport: { width: 1280, height: 900 } })
  const member = await memberContext.newPage()
  await member.goto(link)
  await member.getByRole('heading', { name: 'Приглашение в пространство' }).waitFor({ timeout: 30000 })
  check('5 приглашение: форма открыта по ссылке', true)
  check('5 приглашение: токен удалён из адресной строки', !member.url().includes('token='), 'токен остался в адресе')
  await member.getByLabel('Логин').fill(MEMBER.login)
  await member.getByLabel('Имя').fill(MEMBER.name)
  await member.getByLabel('Пароль', { exact: true }).fill(MEMBER.password)
  await member.getByLabel('Повтор пароля').fill(MEMBER.password)
  await member.getByRole('button', { name: 'Создать аккаунт' }).click()
  await member.getByRole('heading', { name: 'Аккаунт создан' }).waitFor({ timeout: 30000 })
  const memberCodes = await member.getByRole('list', { name: 'Резервные коды' }).locator('li').count()
  check('5 активация: 10 резервных кодов', memberCodes === 10, `кодов: ${memberCodes}`)
  await shot(member, '03-member-codes')
  await member.getByRole('button', { name: 'Перейти в пространство' }).click()
  await member.getByRole('heading', { name: 'Семейное пространство' }).waitFor({ timeout: 30000 })
  check('6 участник: обзор пространства доступен', true)
  check(
    '6 участник: действий владельца нет',
    (await member.getByRole('button', { name: 'Создать приглашение' }).count()) === 0 &&
      (await member.getByRole('button', { name: 'Передать владение' }).count()) === 0,
  )

  // 7. Владелец после перезагрузки видит занятое место и активное приглашение.
  await owner.reload()
  await owner.getByRole('heading', { name: 'Управление пространством' }).waitFor({ timeout: 30000 })
  await owner.getByText('Второе место занято действующим участником.').waitFor({ timeout: 30000 })
  check('7 состав: создание приглашения скрыто при занятом месте', (await visible(owner, 'Создать приглашение')) === false)
  check(
    '7 состав: второй участник виден',
    (await owner.locator('.member-list__name').filter({ hasText: MEMBER.name }).count()) === 1,
  )
  await shot(owner, '04-space-full')
  check(
    '7 передача владения доступна при втором участнике',
    (await owner.getByRole('button', { name: 'Передать владение' }).count()) === 1,
  )

  // 8. Вторая вкладка той же сессии: изменение проходит с общим производным CSRF.
  const secondTab = await ownerContext.newPage()
  await secondTab.goto(`${BASE}/space`)
  await secondTab.getByRole('heading', { name: 'Управление пространством' }).waitFor({ timeout: 30000 })
  check('8 вкладка: сессия и CSRF общие, вход не требуется', (await secondTab.getByRole('heading', { name: 'Вход' }).count()) === 0)
  await secondTab.getByLabel('Текущий пароль').fill(OWNER.password)
  await secondTab.getByRole('button', { name: 'Передать владение' }).click()
  await secondTab.getByText('ожидает подтверждения участника').waitFor({ timeout: 30000 })
  check('8 вкладка: изменяющий запрос с CSRF второй вкладки принят', true)
  await owner.reload()
  await owner.getByRole('button', { name: 'Отменить передачу' }).waitFor({ timeout: 30000 })
  check('8 вкладка: передача видна в первой вкладке после F5', true)
  await owner.getByRole('button', { name: 'Отменить передачу' }).click()
  await owner.getByText('Передача владения отменена.').waitFor({ timeout: 30000 })
  check('8 вкладка: отмена передачи проходит в первой вкладке', true)

  // 9. Исключение участника через отдельную страницу подтверждения.
  const removeButton = owner.getByRole('button', { name: `Исключить участника ${MEMBER.name}` })
  await removeButton.waitFor({ timeout: 30000 })
  await removeButton.click()
  await owner.getByRole('heading', { name: 'Исключение участника' }).waitFor({ timeout: 30000 })
  check('9 исключение: страница подтверждения открыта', true)
  await shot(owner, '05-remove-confirmation')
  await owner.getByRole('button', { name: 'Исключить участника' }).click()
  await owner.getByText(/исключён/).waitFor({ timeout: 30000 })
  check('9 исключение: подтверждение выполнено', true)

  // 10. Сессия исключённого отозвана, повторный вход даёт только экспорт.
  await member.goto(`${BASE}/`)
  await member.getByRole('heading', { name: 'Вход' }).waitFor({ timeout: 30000 })
  check('10 исключение: сессия участника отозвана', true)
  await member.getByLabel('Логин', { exact: true }).fill(MEMBER.login)
  await member.getByLabel('Пароль', { exact: true }).fill(MEMBER.password)
  await member.getByRole('button', { name: 'Войти' }).click()
  await member.getByRole('heading', { name: 'Режим экспорта' }).waitFor({ timeout: 30000 })
  check('10 export_only: экран ограниченного доступа', true)
  check(
    '10 export_only: доступны только экспорт и выход',
    (await member.getByRole('button', { name: 'Получить экспорт' }).count()) === 1 &&
      (await member.getByRole('button', { name: 'Выйти' }).count()) === 1 &&
      (await member.getByRole('heading', { name: 'Управление пространством' }).count()) === 0,
  )
  await member.goto(`${BASE}/space`)
  await member.getByRole('heading', { name: 'Режим экспорта' }).waitFor({ timeout: 30000 })
  check('10 export_only: экраны пространства недоступны', true)
  await shot(member, '06-export-only')

  // 11. После исключения место свободно, передача снова недоступна.
  await owner.reload()
  await owner.getByRole('heading', { name: 'Управление пространством' }).waitFor({ timeout: 30000 })
  await owner.getByRole('button', { name: 'Создать приглашение' }).waitFor({ timeout: 30000 })
  check('11 состав: создание приглашения снова доступно', true)
  check(
    '11 состав: передача владения снова недоступна',
    (await owner.getByRole('button', { name: 'Передать владение' }).count()) === 0 &&
      (await owner.getByText('Передача владения доступна после подключения второго участника.').count()) === 1,
  )
  check(
    '11 состав: исключённый участник исчез из списка',
    (await owner.locator('.member-list__name').filter({ hasText: MEMBER.name }).count()) === 0,
  )
  await shot(owner, '07-space-after-removal')

  // 12. Браузерные хранилища и Cache Storage не содержат токенов и защищённых ответов.
  const ownerStorage = await storageReport(owner)
  const memberStorage = await storageReport(member)
  for (const [label, report] of [
    ['владелец', ownerStorage],
    ['участник', memberStorage],
  ]) {
    check(
      `12 ${label}: localStorage и sessionStorage пусты`,
      report.local.length === 0 && report.session.length === 0,
      `local=${report.local.join(',')} session=${report.session.join(',')}`,
    )
    check(`12 ${label}: IndexedDB без баз`, report.databases.length === 0, report.databases.join(','))
    const apiRequests = report.cached.filter((url) => url.includes('/api/') || url.includes('/chat/'))
    check(
      `12 ${label}: Cache Storage без защищённых ответов`,
      apiRequests.length === 0,
      `${apiRequests.length} из ${report.cached.length}`,
    )
  }
  check(
    '12 service worker: оболочка закэширована',
    ownerStorage.cacheNames.length > 0 && ownerStorage.cached.length > 0,
    `кэшей: ${ownerStorage.cacheNames.length}, записей: ${ownerStorage.cached.length}`,
  )

  await browser.close()
  console.log(`\nUI: PASS ${passed}, FAIL ${failed}`)
  process.exit(failed === 0 ? 0 : 1)
}

main().catch((error) => {
  console.log(`FAIL прогон прерван: ${error && error.message ? error.message : error}`)
  process.exit(1)
})
