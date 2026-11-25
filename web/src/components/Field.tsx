import { useId, type InputHTMLAttributes, type RefObject } from 'react'

interface FieldProps extends Omit<InputHTMLAttributes<HTMLInputElement>, 'id'> {
  label: string
  hint?: string
  error?: string | null
  inputRef?: RefObject<HTMLInputElement | null>
}

/**
 * Поле формы: подпись над полем, подсказка под подписью, ошибка под полем.
 * Подсказка и ошибка связаны через aria-describedby; id уникален через useId.
 */
export default function Field({
  label,
  hint,
  error,
  inputRef,
  className,
  ...rest
}: FieldProps) {
  const id = useId()
  const hintId = `${id}-hint`
  const errorId = `${id}-error`
  const describedBy = [hint !== undefined ? hintId : null, error !== null ? errorId : null]
    .filter(Boolean)
    .join(' ')

  return (
    <div className={['field', className].filter(Boolean).join(' ')}>
      <label className="field__label" htmlFor={id}>
        {label}
      </label>
      {hint !== undefined && (
        <p className="field__hint" id={hintId}>
          {hint}
        </p>
      )}
      <input
        {...rest}
        id={id}
        ref={inputRef}
        className="field__input"
        aria-invalid={error !== null && error !== undefined}
        aria-describedby={describedBy === '' ? undefined : describedBy}
      />
      {error !== null && error !== undefined && (
        <p className="field__error" id={errorId}>
          {error}
        </p>
      )}
    </div>
  )
}
