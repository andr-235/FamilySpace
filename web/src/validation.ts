// Проверки форм: пароль и логин по тем же границам, что Core API.
//
// Клиент проверяет повтор пароля до отправки; в API уходит одно значение.

export const PASSWORD_MIN = 12
export const PASSWORD_MAX = 1024
export const LOGIN_PATTERN = /^[a-z0-9._-]{3,64}$/

export function passwordError(value: string): string | null {
  if (value === '') return 'Введите пароль.'
  if (value.length < PASSWORD_MIN) return `Пароль должен быть не короче ${PASSWORD_MIN} символов.`
  if (value.length > PASSWORD_MAX) return `Пароль должен быть не длиннее ${PASSWORD_MAX} символов.`
  return null
}

export function loginError(value: string): string | null {
  const normalized = value.trim().toLowerCase()
  if (normalized === '') return 'Введите логин.'
  if (!LOGIN_PATTERN.test(normalized)) {
    return 'Логин: 3–64 символа, латинские буквы, цифры, точка, дефис или подчёркивание.'
  }
  return null
}

export function displayNameError(value: string): string | null {
  const trimmed = value.trim()
  if (trimmed === '') return 'Введите имя.'
  if (trimmed.length > 100) return 'Имя должно быть не длиннее 100 символов.'
  return null
}

export function confirmationError(password: string, confirmation: string): string | null {
  if (confirmation === '') return 'Повторите пароль.'
  if (password !== confirmation) return 'Пароли не совпадают.'
  return null
}
