import { afterEach, vi } from 'vitest'

// Глобальная настройка тестов.
//
// Testing Library очищает DOM после каждого теста. При выключенных globals
// Vitest автоочистка не включается, поэтому cleanup регистрируется здесь —
// официальный рецепт из раздела «Setup» документации Testing Library:
// https://testing-library.com/docs/react-testing-library/setup#auto-cleanup-in-vitest

import { cleanup } from '@testing-library/react'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  // Часть тестов выполняется в node-окружении без DOM.
  if (typeof window !== 'undefined') {
    window.localStorage.clear()
    window.sessionStorage.clear()
  }
})
