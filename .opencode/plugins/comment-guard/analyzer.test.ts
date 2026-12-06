import { describe, expect, test } from "bun:test"

import { findCommentWall } from "./analyzer"

function commentLines(count: number): string[] {
  return Array.from({ length: count }, (_, index) => `// строка ${index + 1}`)
}

describe("findCommentWall", () => {
  test("восемь строк комментария молчат", () => {
    const before = "package sample\n"
    const after = `package sample\n\n${commentLines(8).join("\n")}\nfunc work() {}\n`
    expect(findCommentWall(before, after)).toBeNull()
  })

  test("девять строк комментария дают предупреждение", () => {
    const before = "package sample\n"
    const after = `package sample\n\n${commentLines(9).join("\n")}\nfunc work() {}\n`
    const finding = findCommentWall(before, after)
    expect(finding).not.toBeNull()
    expect(finding?.line).toBe(3)
    expect(finding?.reason).toContain("блок 9 строк")
  })

  test("двадцать шесть строк в коротких блоках дают предупреждение по объёму", () => {
    const before = "package sample\n"
    const parts: string[] = ["package sample", ""]
    for (let block = 0; block < 13; block++) {
      parts.push(...commentLines(2), `func helper${block}() {}`, "")
    }
    const finding = findCommentWall(before, parts.join("\n"))
    expect(finding).not.toBeNull()
    expect(finding?.reason).toContain("добавлено 26 строк комментариев")
  })

  test("существующий блок не считается новым", () => {
    const before = `package sample\n\n${commentLines(12).join("\n")}\nfunc work() {}\n`
    const after = `${before}\nfunc extra() {}\n`
    expect(findCommentWall(before, after)).toBeNull()
  })

  test("короткий GoDoc к экспортируемому объявлению не считается", () => {
    const before = "package sample\n"
    const after = `package sample\n\n${commentLines(9).join("\n")}\nfunc Work() {}\n`
    expect(findCommentWall(before, after)).toBeNull()
  })

  test("служебные директивы не считаются", () => {
    const before = "package sample\n"
    const after = [
      "//go:build linux",
      "//go:generate go run ./tools/gen",
      "//go:embed assets/*",
      "",
      "package sample",
      "",
      "func work() {}",
      "",
    ].join("\n")
    expect(findCommentWall(before, after)).toBeNull()
  })

  test("двойной слеш внутри строки не считается комментарием", () => {
    const before = "package sample\n"
    const after = [
      "package sample",
      "",
      "var url = \"https://example.test//path\"",
      "var raw = `line one",
      "// not a comment",
      "line three`",
      "",
      "func work() {}",
      "",
    ].join("\n")
    expect(findCommentWall(before, after)).toBeNull()
  })

  test("хвостовой комментарий после кода не считается", () => {
    const before = "package sample\n"
    const after = "package sample\n\nfunc work() { // делает дело\n}\n"
    expect(findCommentWall(before, after)).toBeNull()
  })

  test("изменённая строка в длинном блоке считается правкой блока", () => {
    const before = `package sample\n\n${commentLines(9).join("\n")}\nfunc work() {}\n`
    const after = before.replace("// строка 5", "// строка 5 изменена")
    const finding = findCommentWall(before, after)
    expect(finding).not.toBeNull()
    expect(finding?.line).toBe(7)
    expect(finding?.reason).toContain("блок 9 строк")
  })

  test("добавление строки в существующий блок из восьми делает блок новым", () => {
    const before = `package sample\n\n${commentLines(8).join("\n")}\nfunc work() {}\n`
    const after = before.replace("// строка 8", "// строка 8\n// строка 9")
    const finding = findCommentWall(before, after)
    expect(finding).not.toBeNull()
    expect(finding?.reason).toContain("блок 9 строк")
  })
})
