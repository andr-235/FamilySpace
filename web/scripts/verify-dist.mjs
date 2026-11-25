// Проверка фактического результата сборки: dist/ содержит установимую PWA,
// кэшируется только оболочка, а ответы /api и /chat не попадают ни в precache,
// ни в runtime-кэш.
import { existsSync, readFileSync, readdirSync, statSync } from 'node:fs'
import { join, resolve } from 'node:path'

const dist = resolve(process.argv[2] ?? 'dist')
const failures = []
const passes = []

function check(condition, message) {
  if (condition) passes.push(message)
  else failures.push(message)
}

function readDist(relative) {
  const file = join(dist, relative)
  return existsSync(file) ? readFileSync(file) : null
}

function pngSize(bytes) {
  const signature = [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]
  const actual = Array.from(bytes.subarray(0, 8))
  if (actual.join() !== signature.join()) return null
  return { width: bytes.readUInt32BE(16), height: bytes.readUInt32BE(20) }
}

check(existsSync(dist) && statSync(dist).isDirectory(), `каталог dist существует: ${dist}`)
if (failures.length > 0) {
  console.error(failures[0])
  process.exit(1)
}

const html = readDist('index.html')?.toString('utf8') ?? ''
check(html.includes('lang="ru"'), 'index.html: lang="ru"')
check(
  (html.match(/<link rel="manifest" href="\/manifest\.webmanifest">/g) ?? []).length === 1,
  'index.html: ровно одна ссылка на /manifest.webmanifest',
)
check(/<meta name="theme-color" content="#FAF7F2"\s*\/?>/.test(html), 'index.html: theme-color #FAF7F2')
check(
  (html.match(/<link rel="icon"[^>]*href="\/icons\/familyspace-192\.png"/g) ?? []).length === 1,
  'index.html: иконка вкладки указывает на существующий PNG',
)
check(!html.includes('registerSW.js'), 'index.html: нет второго (HTML) способа регистрации service worker')
check(
  (html.match(/<script[^>]*src="\/assets\//g) ?? []).length === 1,
  'index.html: единственный модуль приложения, оболочка собирается из dist/assets',
)

const manifestText = readDist('manifest.webmanifest')?.toString('utf8') ?? ''
let manifest = null
try {
  manifest = JSON.parse(manifestText)
  passes.push('manifest.webmanifest: валидный JSON')
} catch {
  failures.push('manifest.webmanifest: некорректный JSON')
}

if (manifest) {
  const expected = {
    name: 'FamilySpace',
    short_name: 'FamilySpace',
    lang: 'ru',
    start_url: '/',
    scope: '/',
    display: 'standalone',
    theme_color: '#FAF7F2',
    background_color: '#FAF7F2',
  }
  for (const [field, value] of Object.entries(expected)) {
    check(manifest[field] === value, `manifest.${field} = ${JSON.stringify(value)}`)
  }

  const icons = Array.isArray(manifest.icons) ? manifest.icons : []
  check(icons.length >= 3, 'manifest: не менее трёх иконок')
  check(
    icons.some((icon) => icon.purpose === 'maskable' && icon.sizes === '512x512'),
    'manifest: maskable-иконка 512x512',
  )
  check(
    icons.some((icon) => icon.sizes === '192x192' && icon.type === 'image/png'),
    'manifest: PNG 192x192',
  )

  for (const icon of icons) {
    check(typeof icon.src === 'string' && icon.src.startsWith('/icons/'), `manifest: локальный путь ${icon.src}`)
    const bytes = readDist(icon.src.replace(/^\//, ''))
    check(bytes !== null, `dist: файл иконки на месте — ${icon.src}`)
    if (!bytes) continue
    const size = pngSize(bytes)
    check(size !== null, `dist: ${icon.src} — настоящий PNG`)
    const [width, height] = (icon.sizes ?? '').split('x').map(Number)
    check(
      size !== null && size.width === width && size.height === height,
      `dist: ${icon.src} — размеры ${icon.sizes} совпадают с файлом`,
    )
  }
}

const sw = readDist('sw.js')?.toString('utf8') ?? ''
check(sw.length > 0, 'dist/sw.js: service worker собран')
check(sw.includes('skipWaiting()') && sw.includes('clientsClaim()'), 'sw.js: автообновление (skipWaiting + clientsClaim)')
check(sw.includes('cleanupOutdatedCaches()'), 'sw.js: старые кэши удаляются без ручной очистки')
check(
  sw.includes('NavigationRoute') && sw.includes('createHandlerBoundToURL("index.html")'),
  'sw.js: navigation fallback на index.html',
)
check(
  sw.includes('denylist:[/^\\/api(?:\\/|$)/') && sw.includes('/^\\/chat(?:\\/|$)/'),
  'sw.js: denylist /api и /chat встроен в navigation fallback',
)

const precacheUrls = [...sw.matchAll(/url:"([^"]+)"/g)].map((match) => match[1])
check(precacheUrls.length > 0, `sw.js: precache заполнен (${precacheUrls.length} записей)`)
check(precacheUrls.includes('index.html'), 'sw.js: index.html в precache')
check(
  precacheUrls.some((url) => url.endsWith('.js')) && precacheUrls.some((url) => url.endsWith('.css')),
  'sw.js: JS и CSS оболочки в precache',
)
const fontEntries = precacheUrls.filter((url) => url.endsWith('.woff2'))
check(fontEntries.length >= 3, `sw.js: локальные WOFF2 в precache (${fontEntries.length} записей)`)
const apiEntries = precacheUrls.filter((url) => /^(?:\/)?(?:api|chat)(?:\/|$)/.test(url))
check(apiEntries.length === 0, 'sw.js: в precache нет ни одного пути /api или /chat')
check(
  precacheUrls.every((url) => !url.startsWith('http://') && !url.startsWith('https://')),
  'sw.js: precache не содержит внешних адресов',
)

const runtimeStrategy = /\b(?:NetworkFirst|CacheFirst|StaleWhileRevalidate|NetworkOnly)\b/
check(!runtimeStrategy.test(sw), 'sw.js: на ответы API не назначена runtime-стратегия кэширования')

const workboxFile = readdirSync(dist).find((name) => /^workbox-[0-9a-f]+\.js$/.test(name))
check(Boolean(workboxFile), 'dist: Workbox-модуль собран рядом с sw.js')
check(
  workboxFile ? sw.includes(`./${workboxFile.replace(/\.js$/, '')}`) : false,
  `sw.js: ссылается на Workbox-модуль ${workboxFile ?? ''}`,
)

const assetFiles = existsSync(join(dist, 'assets')) ? readdirSync(join(dist, 'assets')) : []
check(assetFiles.some((name) => name.endsWith('.js')), 'dist/assets: JS приложения')
check(assetFiles.some((name) => name.endsWith('.css')), 'dist/assets: CSS приложения')
const fontFiles = assetFiles.filter((name) => name.endsWith('.woff2'))
check(fontFiles.length >= 3, `dist/assets: локальные шрифты WOFF2 (${fontFiles.length} файлов)`)
for (const name of fontFiles) {
  const bytes = readDist(`assets/${name}`)
  check(
    bytes !== null && bytes.subarray(0, 4).toString('latin1') === 'wOF2',
    `dist/assets: ${name} — настоящий WOFF2`,
  )
}
check(
  assetFiles.every((name) => !/^(?:api|chat)(?:[.-]|$)/i.test(name)),
  'dist/assets: нет файлов, относящихся к API',
)

const builtCss = assetFiles.filter((name) => name.endsWith('.css')).map((name) => readDist(`assets/${name}`)?.toString('utf8') ?? '').join('\n')
if (manifest) {
  const css = builtCss.toLowerCase()
  check(
    css.includes(manifest.background_color.toLowerCase()) && css.includes('#faf7f2'),
    `CSS сборки: canvas ${manifest.background_color} присутствует в оформлении`,
  )
  check(
    fontFiles.every((name) => builtCss.includes(name)),
    'CSS сборки: каждая локальная гарнитура подключена из assets',
  )
}

for (const message of passes) console.log(`PASS ${message}`)
for (const message of failures) console.error(`FAIL ${message}`)
console.log(`\nИтог: ${passes.length} проверок пройдено, ${failures.length} провалено.`)
process.exit(failures.length === 0 ? 0 : 1)
