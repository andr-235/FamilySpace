// @vitest-environment node
import { spawnSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join } from 'node:path'
import { randomUUID } from 'node:crypto'
import { afterEach, describe, expect, it } from 'vitest'

// Проверка сканера секретов как отдельного процесса: только так доказывается
// фактический exit code и отсутствие значения в диагностическом выводе.

const SCRIPT = join(process.cwd(), 'scripts', 'verify-secrets.mjs')

const temporaryDirectories: string[] = []

afterEach(() => {
  for (const directory of temporaryDirectories.splice(0)) {
    rmSync(directory, { recursive: true, force: true })
  }
})

function createWorkspace(): string {
  const directory = mkdtempSync(join(tmpdir(), 'familyspace-74-secrets-'))
  temporaryDirectories.push(directory)
  return directory
}

function writeEnv(directory: string, name: string, value: string): string {
  const file = join(directory, '.env')
  writeFileSync(file, `# тестовое окружение\n${name}=${value}\n`)
  return file
}

function writeDistFile(directory: string, relativePath: string, content: string): string {
  const file = join(directory, relativePath)
  mkdirSync(dirname(file), { recursive: true })
  writeFileSync(file, content)
  return file
}

function runScanner(args: string[]) {
  const result = spawnSync(process.execPath, [SCRIPT, ...args], { encoding: 'utf8' })
  const output = `${result.stdout ?? ''}${result.stderr ?? ''}`
  // Пути в выводе нормализуются, чтобы проверки одинаково работали на Windows.
  return { status: result.status, output: output.replaceAll('\\', '/') }
}

describe('verify-secrets.mjs', () => {
  it('находит утечку, возвращает ошибку и не печатает значение', () => {
    const root = createWorkspace()
    const marker = `fs74-leak-${randomUUID()}`
    const envFile = writeEnv(root, 'CORE_DB_PASSWORD', marker)
    writeDistFile(root, 'dist/assets/index.js', `window.__leak = ${JSON.stringify(marker)}\n`)

    const { status, output } = runScanner([
      '--dist',
      join(root, 'dist'),
      '--env',
      envFile,
    ])

    expect(status).not.toBe(0)
    expect(output).not.toContain(marker)
    expect(output).toContain('CORE_DB_PASSWORD')
    expect(output).toContain('assets/index.js')
    expect(output).toContain('FAIL')
  })

  it('читает значение, записанное в формате .env по правилам Node', () => {
    const root = createWorkspace()
    const marker = `fs74-export-${randomUUID()}`
    const envFile = join(root, '.env')
    writeFileSync(
      envFile,
      `# комментарий\nexport CORE_DB_PASSWORD="${marker}" # хвостовой комментарий\n`,
    )
    writeDistFile(root, 'dist/assets/index.js', `window.__leak = ${JSON.stringify(marker)}\n`)

    const { status, output } = runScanner([
      '--dist',
      join(root, 'dist'),
      '--env',
      envFile,
    ])

    expect(status).not.toBe(0)
    expect(output).toContain('CORE_DB_PASSWORD')
    expect(output).not.toContain(marker)
  })

  it('пропускает сборку без утечек с кодом 0', () => {
    const root = createWorkspace()
    const envFile = writeEnv(root, 'CORE_DB_PASSWORD', `fs74-safe-${randomUUID()}`)
    writeDistFile(root, 'dist/assets/index.js', 'console.log("FamilySpace")\n')

    const { status, output } = runScanner([
      '--dist',
      join(root, 'dist'),
      '--env',
      envFile,
    ])

    expect(status).toBe(0)
    expect(output).toContain('совпадений: 0')
    expect(output).toContain('утечек серверных значений не найдено')
  })

  it('находит опасный маркер конфигурации во вложенном файле', () => {
    const root = createWorkspace()
    const envFile = writeEnv(root, 'CORE_DB_PASSWORD', `fs74-safe-${randomUUID()}`)
    writeDistFile(
      root,
      'dist/assets/nested/index.js',
      'const url = "https://user:pass@postgres:5432/familyspace"\n',
    )

    const { status, output } = runScanner([
      '--dist',
      join(root, 'dist'),
      '--env',
      envFile,
    ])

    expect(status).not.toBe(0)
    expect(output).toContain('postgres:5432')
    expect(output).toContain('assets/nested/index.js')
  })

  it('возвращает ошибку при отсутствии каталога сборки', () => {
    const root = createWorkspace()
    const envFile = writeEnv(root, 'CORE_DB_PASSWORD', `fs74-safe-${randomUUID()}`)

    const { status, output } = runScanner([
      '--dist',
      join(root, 'missing-dist'),
      '--env',
      envFile,
    ])

    expect(status).not.toBe(0)
    expect(output).toContain('dist не найден')
  })

  it('возвращает ошибку при отсутствии файла окружения', () => {
    const root = createWorkspace()
    writeDistFile(root, 'dist/assets/index.js', 'console.log("FamilySpace")\n')

    const { status, output } = runScanner([
      '--dist',
      join(root, 'dist'),
      '--env',
      join(root, 'missing.env'),
    ])

    expect(status).not.toBe(0)
    expect(output).toContain('файл окружения не найден')
  })
})
