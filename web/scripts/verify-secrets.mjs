// Проверка production-сборки клиента на серверные секреты.
//
// Скрипт ищет в dist/ фактические значения серверных переменных из файлов
// окружения и известные опасные маркеры конфигурации. Значения переменных не
// печатаются ни при успехе, ни при обнаружении совпадения: в выводе только
// имена переменных, файлы и количество проверок.
//
// Использование:
//   node scripts/verify-secrets.mjs [--dist <каталог>] [--env <файл>]...
//
// Без --env берутся .env (если есть) и .env.example из корня проекта, найденного
// подъёмом от текущего каталога. Отсутствие .env — явный локализованный SKIP, а
// не доказательство отсутствия утечек: демонстрационные значения .env.example
// проверяются всегда.

import { existsSync, readFileSync, readdirSync } from 'node:fs'
import { dirname, join, relative, resolve } from 'node:path'
import { parseEnv } from 'node:util'

// Серверная конфигурация: эти переменные не должны попадать в клиентскую сборку.
const SERVER_VARIABLES = [
  'POSTGRES_USER',
  'POSTGRES_PASSWORD',
  'CORE_DB_PASSWORD',
  'CHAT_DB_PASSWORD',
  'CORE_DATABASE_DSN',
  'CHAT_DATABASE_DSN',
  'S3_ENDPOINT',
  'S3_REGION',
  'S3_ACCESS_KEY',
  'S3_SECRET_KEY',
  'S3_BUCKET',
]

// Слишком короткие значения дают ложные совпадения на обычных словах. Они
// пропускаются с явным учётом покрытия, а не молча.
const MIN_VALUE_LENGTH = 4

const CONFIG_MARKERS = [
  { label: 'строка подключения postgres://', value: 'postgres://' },
  { label: 'строка подключения postgresql://', value: 'postgresql://' },
  { label: 'имя переменной CORE_DATABASE_DSN', value: 'CORE_DATABASE_DSN' },
  { label: 'имя переменной CHAT_DATABASE_DSN', value: 'CHAT_DATABASE_DSN' },
  { label: 'имя переменной POSTGRES_PASSWORD', value: 'POSTGRES_PASSWORD' },
  { label: 'имя переменной S3_ACCESS_KEY', value: 'S3_ACCESS_KEY' },
  { label: 'имя переменной S3_SECRET_KEY', value: 'S3_SECRET_KEY' },
  { label: 'публичная переменная VITE_S3_', value: 'VITE_S3_' },
  { label: 'публичная переменная VITE_POSTGRES', value: 'VITE_POSTGRES' },
  { label: 'публичная переменная VITE_CORE_DB_', value: 'VITE_CORE_DB_' },
  { label: 'публичная переменная VITE_CHAT_DB_', value: 'VITE_CHAT_DB_' },
  { label: 'публичная переменная VITE_CORE_DATABASE', value: 'VITE_CORE_DATABASE' },
  { label: 'публичная переменная VITE_CHAT_DATABASE', value: 'VITE_CHAT_DATABASE' },
  { label: 'внутренний адрес core-api:8080', value: 'core-api:8080' },
  { label: 'внутренний адрес chat:8080', value: 'chat:8080' },
  { label: 'внутренний адрес postgres:5432', value: 'postgres:5432' },
  { label: 'внутренний адрес storage:8333', value: 'storage:8333' },
]

const DEFAULT_DIST = 'dist'

function parseArguments(argv) {
  const distDirs = []
  const envFiles = []

  for (let index = 0; index < argv.length; index += 1) {
    const argument = argv[index]

    if (argument === '--dist' || argument === '--env') {
      const value = argv[index + 1]
      if (typeof value !== 'string' || value === '') {
        throw new Error(`параметр ${argument} требует путь`)
      }
      if (argument === '--dist') distDirs.push(value)
      else envFiles.push(value)
      index += 1
      continue
    }

    if (argument === '--help' || argument === '-h') {
      return { help: true }
    }

    throw new Error(`неизвестный аргумент: ${argument}`)
  }

  if (distDirs.length > 1) {
    throw new Error('параметр --dist указан более одного раза')
  }

  return {
    help: false,
    dist: distDirs[0] ?? DEFAULT_DIST,
    envFiles,
  }
}

function printHelp() {
  console.log('Проверка отсутствия серверных секретов в production-сборке клиента.')
  console.log('Использование: node scripts/verify-secrets.mjs [--dist <каталог>] [--env <файл>]...')
  console.log('Без --env проверяются .env (если есть) и .env.example корня проекта.')
}

// Корень проекта определяется по .env.example: web/ — подкаталог репозитория,
// поэтому поиск начинается от текущего каталога и поднимается вверх.
function findEnvRoot(startDirectory) {
  let directory = resolve(startDirectory)

  for (let depth = 0; depth < 6; depth += 1) {
    if (existsSync(join(directory, '.env.example'))) {
      return directory
    }

    const parent = dirname(directory)
    if (parent === directory) break
    directory = parent
  }

  return null
}

function resolveSources(explicitFiles) {
  const sources = []

  for (const file of explicitFiles) {
    const absolute = resolve(file)
    if (!existsSync(absolute)) {
      throw new Error(`файл окружения не найден: ${file}`)
    }
    sources.push({ file: absolute })
  }

  if (sources.length > 0) return sources

  const root = findEnvRoot(process.cwd())
  if (root === null) {
    throw new Error('не найден .env.example: укажите источник значений через --env')
  }

  const localEnv = join(root, '.env')

  // Локальный .env добавляется всегда: если файла нет, это явный SKIP в выводе,
  // а не молчаливое отсутствие проверки.
  return [
    { file: localEnv },
    { file: join(root, '.env.example') },
  ]
}

// Разбор .env выполняется официальным util.parseEnv (Node 20.12+/24): он
// обрабатывает комментарии, export, кавычки и многострочные значения, поэтому
// проверка не теряет значение из-за формата файла. Нужны только известные
// серверные переменные; пустые значения не проверяются.
function readServerValues(file) {
  const parsed = parseEnv(readFileSync(file, 'utf8'))
  const values = new Map()

  for (const name of SERVER_VARIABLES) {
    const value = parsed[name]
    if (typeof value === 'string' && value !== '') values.set(name, value)
  }

  return values
}

function listFiles(directory) {
  const files = []

  for (const entry of readdirSync(directory, { withFileTypes: true })) {
    const fullPath = join(directory, entry.name)
    if (entry.isDirectory()) {
      files.push(...listFiles(fullPath))
    } else if (entry.isFile()) {
      files.push(fullPath)
    }
  }

  return files
}

function collectSources(explicitFiles) {
  const sources = resolveSources(explicitFiles).map((source) => {
    if (!existsSync(source.file)) {
      return { ...source, skipped: true, values: new Map(), missing: [] }
    }

    const values = readServerValues(source.file)
    const missing = SERVER_VARIABLES.filter((name) => !values.has(name))
    return { ...source, skipped: false, values, missing }
  })

  const checked = sources.filter((source) => !source.skipped)
  if (checked.length === 0) {
    throw new Error('нет ни одного файла окружения с серверными переменными')
  }

  return sources
}

function buildNeedles(sources) {
  const valuesByName = new Map()

  for (const source of sources) {
    if (source.skipped) continue
    for (const [name, value] of source.values) {
      if (value.length < MIN_VALUE_LENGTH) continue
      const names = valuesByName.get(value) ?? new Set()
      names.add(name)
      valuesByName.set(value, names)
    }
  }

  const needles = []
  const shortNames = []

  for (const source of sources) {
    if (source.skipped) continue
    for (const [name, value] of source.values) {
      if (value.length < MIN_VALUE_LENGTH && !shortNames.includes(name)) {
        shortNames.push(name)
      }
    }
  }

  for (const [value, names] of valuesByName) {
    needles.push({
      label: `значение переменной ${[...names].sort().join(' / ')}`,
      bytes: Buffer.from(value, 'utf8'),
    })
  }

  for (const marker of CONFIG_MARKERS) {
    needles.push({ label: marker.label, bytes: Buffer.from(marker.value, 'utf8') })
  }

  return { needles, shortNames, uniqueValues: valuesByName.size }
}

function main() {
  const options = parseArguments(process.argv.slice(2))
  if (options.help) {
    printHelp()
    return 0
  }

  const dist = resolve(options.dist)
  if (!existsSync(dist)) {
    throw new Error(`каталог dist не найден: ${options.dist}`)
  }

  const files = listFiles(dist)
  if (files.length === 0) {
    throw new Error(`каталог dist пуст: ${options.dist}`)
  }

  const sources = collectSources(options.envFiles)
  const { needles, shortNames, uniqueValues } = buildNeedles(sources)
  const matches = []

  for (const file of files) {
    const content = readFileSync(file)
    for (const needle of needles) {
      if (content.includes(needle.bytes)) {
        matches.push({ file: relative(dist, file), label: needle.label })
      }
    }
  }

  const variableChecks = sources.reduce(
    (total, source) => total + (source.skipped ? 0 : source.values.size),
    0,
  )

  console.log('Проверка секретов в production-сборке клиента')
  console.log(`dist: ${dist}`)
  console.log(`файлов проверено: ${files.length}`)
  console.log('источники значений:')

  for (const source of sources) {
    if (source.skipped) {
      console.log(`  ${source.file} — SKIP: файл отсутствует`)
      continue
    }
    const missing = source.missing.length > 0 ? `; отсутствуют: ${source.missing.join(', ')}` : ''
    console.log(`  ${source.file} — переменных: ${source.values.size}${missing}`)
  }

  console.log(`значений серверных переменных проверено: ${variableChecks} (уникальных значений: ${uniqueValues})`)
  if (shortNames.length > 0) {
    console.log(`пропущено слишком коротких значений: ${shortNames.join(', ')} (короче ${MIN_VALUE_LENGTH} символов)`)
  }
  console.log(`маркеров конфигурации: ${CONFIG_MARKERS.length}`)
  console.log(`совпадений: ${matches.length}`)

  for (const match of matches) {
    console.error(`FAIL ${match.label} найдено в файле ${match.file}`)
  }

  if (matches.length > 0) {
    console.error(`Итог: найдено ${matches.length} совпадений, проверка не пройдена.`)
    return 1
  }

  console.log('Итог: утечек серверных значений не найдено.')
  return 0
}

try {
  process.exitCode = main()
} catch (error) {
  const message = error instanceof Error ? error.message : 'неизвестная ошибка'
  console.error(`FAIL ${message}`)
  process.exitCode = 1
}
