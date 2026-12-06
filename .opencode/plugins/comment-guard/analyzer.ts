// Анализ объёма комментариев в Go-файле по сравнению двух версий.
//
// Модуль считает только то, что видно из текста: добавленные или изменённые
// строки комментариев. Смысл фразы не оценивается, поэтому правило остаётся
// предсказуемым и не требует внешней модели.

/** Пороги проверки: длина одного блока и число строк за операцию. */
export interface Limits {
  readonly maxBlockLines?: number
  readonly maxOperationLines?: number
}

/** Найденное превышение: строка в итоговом файле и причина. */
export interface Finding {
  readonly line: number
  readonly reason: string
}

interface LineInfo {
  /** Строка целиком является комментарием, а не кодом с хвостовым комментарием. */
  readonly comment: boolean
  /** Служебная директива вида //go:build, //go:embed, //go:generate. */
  readonly directive: boolean
}

const DEFAULT_MAX_BLOCK_LINES = 8
const DEFAULT_MAX_OPERATION_LINES = 25

/** Возвращает превышение или null, если объём комментариев в норме. */
export function findCommentWall(before: string, after: string, limits: Limits = {}): Finding | null {
  const maxBlock = limits.maxBlockLines ?? DEFAULT_MAX_BLOCK_LINES
  const maxOperation = limits.maxOperationLines ?? DEFAULT_MAX_OPERATION_LINES

  const lines = splitLines(after)
  const info = scanGo(lines)
  const docComment = goDocLines(lines, info)
  const countable = (index: number) => info[index].comment && !info[index].directive && !docComment.has(index)

  const addedComments = addedIndices(before, after).filter(countable)
  if (addedComments.length === 0) return null

  let blockLine: number | null = null
  let blockLength = 0
  for (let start = 0; start < lines.length; start++) {
    if (!countable(start)) continue
    let end = start
    while (end + 1 < lines.length && countable(end + 1)) end++
    const length = end - start + 1
    if (length > maxBlock && blockLine === null) {
      const firstAdded = addedComments.find((index) => index >= start && index <= end)
      if (firstAdded !== undefined) {
        blockLine = firstAdded
        blockLength = length
      }
    }
    start = end
  }

  const reasons: string[] = []
  if (blockLine !== null) reasons.push(`блок ${blockLength} строк (порог ${maxBlock})`)
  if (addedComments.length > maxOperation) {
    reasons.push(`добавлено ${addedComments.length} строк комментариев (порог ${maxOperation})`)
  }
  if (reasons.length === 0) return null

  return { line: (blockLine ?? addedComments[0]) + 1, reason: reasons.join("; ") }
}

function splitLines(text: string): string[] {
  return text.split(/\r?\n/)
}

// Индексы строк итогового файла, которых не было в исходном. Сравнение по
// кратностям, а не по позициям: перенос существующей строки не считается
// добавлением, а изменение текста — считается.
function addedIndices(before: string, after: string): number[] {
  const remaining = new Map<string, number>()
  for (const line of splitLines(before)) {
    remaining.set(line, (remaining.get(line) ?? 0) + 1)
  }
  const added: number[] = []
  splitLines(after).forEach((line, index) => {
    const count = remaining.get(line) ?? 0
    if (count > 0) {
      remaining.set(line, count - 1)
      return
    }
    added.push(index)
  })
  return added
}

// Определяет, является ли строка комментарием и не находится ли она внутри
// строкового литерала. Состояние переносится между строками только для
// блочного комментария и сырой строки: обычная строка и руна в Go не
// занимают несколько строк.
function scanGo(lines: readonly string[]): LineInfo[] {
  type Mode = "code" | "block" | "raw" | "string" | "rune"

  let mode: Mode = "code"
  return lines.map((line) => {
    const startMode = mode
    let comment = startMode === "block"
    let directive = false

    const first = firstNonSpace(line)
    if (startMode === "code") {
      comment = line.startsWith("//", first) || line.startsWith("/*", first)
    }

    let i = 0
    while (i < line.length) {
      if (mode === "code") {
        if (line.startsWith("//", i)) {
          if (comment) directive = line.slice(i).startsWith("//go:")
          break
        }
        if (line.startsWith("/*", i)) {
          mode = "block"
          i += 2
          continue
        }
        if (line[i] === '"') {
          mode = "string"
          i++
          continue
        }
        if (line[i] === "`") {
          mode = "raw"
          i++
          continue
        }
        if (line[i] === "'") {
          mode = "rune"
          i++
          continue
        }
        if (comment && i >= first) comment = false
        i++
        continue
      }

      if (mode === "block") {
        const end = line.indexOf("*/", i)
        if (end === -1) {
          i = line.length
          break
        }
        mode = "code"
        i = end + 2
        continue
      }

      if (mode === "raw") {
        const end = line.indexOf("`", i)
        if (end === -1) {
          i = line.length
          break
        }
        mode = "code"
        i = end + 1
        continue
      }

      if (mode === "string") {
        if (line[i] === "\\") {
          i += 2
          continue
        }
        if (line[i] === '"') mode = "code"
        i++
        continue
      }

      if (line[i] === "\\") {
        i += 2
        continue
      }
      if (line[i] === "'") mode = "code"
      i++
    }

    // Обычная строка и руна не продолжаются на следующей строке; если
    // закрывающая кавычка не найдена, строка всё равно закончилась.
    if (mode === "string" || mode === "rune") mode = "code"

    return { comment, directive }
  })
}

function firstNonSpace(line: string): number {
  let index = 0
  while (index < line.length && (line[index] === " " || line[index] === "\t")) index++
  return index
}

// Строки doc-комментария к экспортируемому объявлению не считаются: по §18
// GoDoc — отдельный, ожидаемый вид комментария, а не простыня.
function goDocLines(lines: readonly string[], info: readonly LineInfo[]): Set<number> {
  const exported = /^(?:func\s+(?:\([^)]*\)\s*)?[A-Z][A-Za-z0-9_]*|(?:type|var|const)\s+(?:[A-Z][A-Za-z0-9_]*|\())/

  const doc = new Set<number>()
  for (let start = 0; start < lines.length; start++) {
    if (!info[start].comment) continue
    let end = start
    while (end + 1 < lines.length && info[end + 1].comment) end++

    const indented = firstNonSpace(lines[start]) !== 0
    const next = lines[end + 1]
    if (!indented && next !== undefined && exported.test(next)) {
      for (let index = start; index <= end; index++) doc.add(index)
    }
    start = end
  }
  return doc
}
