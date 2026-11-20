import { describe, expect, it } from 'vitest'
import icon192 from '../../public/icons/familyspace-192.png?inline'
import icon512 from '../../public/icons/familyspace-512.png?inline'
import maskable512 from '../../public/icons/familyspace-maskable-512.png?inline'
import { pwaManifest } from '../../pwa.config'

const PNG_SIGNATURE = [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]

function pngBytes(dataUrl: string): Uint8Array {
  const marker = dataUrl.indexOf(',')
  expect(marker).toBeGreaterThan(-1)
  const encoded = dataUrl.slice(marker + 1)
  expect(encoded.length).toBeGreaterThan(0)
  return Uint8Array.from(atob(encoded), (char) => char.charCodeAt(0))
}

function describePng(dataUrl: string) {
  const bytes = pngBytes(dataUrl)
  const header = Array.from(bytes.slice(0, 8))
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength)
  return {
    header,
    chunkType: String.fromCharCode(...bytes.slice(12, 16)),
    width: view.getUint32(16),
    height: view.getUint32(20),
    bitDepth: bytes[24],
    colorType: bytes[25],
    interlace: bytes[28],
  }
}

const ICONS = [
  ['familyspace-192.png', icon192, 192],
  ['familyspace-512.png', icon512, 512],
  ['familyspace-maskable-512.png', maskable512, 512],
] as const

describe('иконки PWA', () => {
  it.each(ICONS)('%s — настоящий PNG нужного размера', (_name, dataUrl, size) => {
    const png = describePng(dataUrl)
    expect(png.header).toEqual(PNG_SIGNATURE)
    expect(png.chunkType).toBe('IHDR')
    expect(png.width).toBe(size)
    expect(png.height).toBe(size)
    expect(png.bitDepth).toBe(8)
    expect(png.colorType).toBe(6)
    expect(png.interlace).toBe(0)
  })

  it('каждая иконка манифеста существует и совпадает по размеру', () => {
    const bySource = new Map<string, Uint8Array>([
      ['/icons/familyspace-192.png', pngBytes(icon192)],
      ['/icons/familyspace-512.png', pngBytes(icon512)],
      ['/icons/familyspace-maskable-512.png', pngBytes(maskable512)],
    ])

    for (const icon of pwaManifest.icons ?? []) {
      const bytes = bySource.get(icon.src)
      expect(bytes, icon.src).toBeDefined()
      const [width, height] = (icon.sizes ?? '').split('x').map(Number)
      const view = new DataView(bytes!.buffer, bytes!.byteOffset, bytes!.byteLength)
      expect([view.getUint32(16), view.getUint32(20)]).toEqual([width, height])
    }
  })
})
