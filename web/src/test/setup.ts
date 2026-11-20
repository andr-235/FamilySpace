// Глобальная настройка тестов.
//
// Testing Library очищает DOM после каждого теста. При выключенных globals
// Vitest автоочистка не включается, поэтому cleanup регистрируется здесь —
// официальный рецепт из раздела «Setup» документации Testing Library:
// https://testing-library.com/docs/react-testing-library/setup#auto-cleanup-in-vitest

import { cleanup } from '@testing-library/react'
import { afterEach } from 'vitest'

afterEach(() => {
  cleanup()
})
