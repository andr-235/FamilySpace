import type { ButtonHTMLAttributes, ReactNode } from 'react'

type Variant = 'primary' | 'secondary' | 'danger' | 'text' | 'danger-text'

interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: Variant
  children: ReactNode
}

const CLASSES: Record<Variant, string> = {
  primary: 'button-primary',
  secondary: 'button-secondary',
  danger: 'button-danger',
  text: 'button-text',
  'danger-text': 'button-text button-text--danger',
}

/**
 * Кнопка одного из состояний DESIGN.md. Подпись не меняется во время запроса:
 * кнопка блокируется, а статус объявляется рядом в role="status".
 */
export default function Button({
  variant = 'primary',
  type = 'button',
  className,
  children,
  ...rest
}: ButtonProps) {
  return (
    <button type={type} className={[CLASSES[variant], className].filter(Boolean).join(' ')} {...rest}>
      {children}
    </button>
  )
}
