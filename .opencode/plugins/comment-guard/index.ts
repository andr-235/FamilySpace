// Локальный хук FamilySpace: после правки .go предупреждает о простынях
// комментариев. Хук считает объём, ничего не блокирует и не редактирует.
//
// Снимок файла делается до выполнения инструмента и сравнивается с файлом
// после, поэтому старые комментарии и форматирование не считаются новыми.

import { readFile } from "node:fs/promises"
import { isAbsolute, relative, resolve } from "node:path"

import { Plugin } from "@opencode/plugin"

import { findCommentWall, type Finding } from "./analyzer"

const EDIT_TOOLS = new Set(["edit", "write", "patch"])
const PATCH_HEADER = /^\*\*\* (?:Add File|Update File|Delete File|Move to): (.+)$/

interface Snapshot {
  readonly files: Map<string, string | null>
}

const pending = new Map<string, Snapshot>()

export default Plugin.define({
  id: "familyspace.comment-guard",
  async setup(ctx) {
    const root = ctx.location.directory

    const before = await ctx.tool.hook("execute.before", async (event) => {
      if (!EDIT_TOOLS.has(event.tool)) return
      const files = new Map<string, string | null>()
      for (const file of affectedPaths(event.tool, event.input, root)) {
        files.set(file, await readText(file))
      }
      if (files.size === 0) return
      // Ограничение размера защищает от утечки снимков, если хук после
      // выполнения не сработал из-за прерывания.
      if (pending.size > 100) pending.clear()
      pending.set(event.id, { files })
    })

    const after = await ctx.tool.hook("execute.after", async (event) => {
      const snapshot = pending.get(event.id)
      pending.delete(event.id)
      if (!snapshot || event.status !== "completed") return

      const warnings: string[] = []
      for (const [file, beforeText] of snapshot.files) {
        if (!file.endsWith(".go")) continue
        const afterText = await readText(file)
        if (afterText === null) continue
        const finding = findCommentWall(beforeText ?? "", afterText)
        if (!finding) continue
        warnings.push(describe(root, file, finding))
      }
      if (warnings.length === 0) return

      event.result = {
        ...event.result,
        content: appendText(event.result.content, warningText(warnings)),
      }
    })

    return async () => {
      await before.dispose()
      await after.dispose()
      pending.clear()
    }
  },
})

function affectedPaths(tool: string, input: unknown, root: string): string[] {
  if (typeof input !== "object" || input === null) return []
  const record = input as Record<string, unknown>

  if (tool === "patch") {
    if (typeof record.patchText !== "string") return []
    return patchPaths(record.patchText).map((file) => absolute(file, root))
  }

  const file = typeof record.path === "string" ? record.path : record.filePath
  return typeof file === "string" ? [absolute(file, root)] : []
}

function patchPaths(patchText: string): string[] {
  const paths: string[] = []
  for (const line of patchText.split(/\r?\n/)) {
    const match = PATCH_HEADER.exec(line)
    if (match) paths.push(match[1].trim())
  }
  return paths
}

function absolute(file: string, root: string): string {
  return isAbsolute(file) ? file : resolve(root, file)
}

async function readText(file: string): Promise<string | null> {
  try {
    return await readFile(file, "utf8")
  } catch {
    return null
  }
}

function describe(root: string, file: string, finding: Finding): string {
  const shown = relative(root, file)
  const path = shown === "" || shown.startsWith("..") || isAbsolute(shown) ? file : shown
  return `${path}:${finding.line} — ${finding.reason}`
}

function warningText(warnings: readonly string[]): string {
  return [
    `comment-guard: ${warnings.join("; ")}.`,
    "Сократи пересказ. Оставь только неочевидное поведение, причину решения или важное ограничение.",
  ].join(" ")
}

function appendText(content: unknown, text: string): unknown {
  if (typeof content === "string") return `${content}\n\n${text}`
  if (Array.isArray(content)) return [...content, { type: "text", text }]
  return [{ type: "text", text }]
}
