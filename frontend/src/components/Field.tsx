import type { InputHTMLAttributes, ReactNode } from 'react'
import styles from './Field.module.css'

type FieldProps = {
  label: string
  hint?: string
  htmlFor?: string
  className?: string
  children: ReactNode
}

export function Field({ label, hint, htmlFor, className, children }: FieldProps) {
  const classes = [styles.field, className].filter(Boolean).join(' ')
  return (
    <div className={classes}>
      <label className={styles.label} htmlFor={htmlFor}>
        {label}
      </label>
      {children}
      {hint ? <div className={styles.hint}>{hint}</div> : null}
    </div>
  )
}

type TextInputProps = InputHTMLAttributes<HTMLInputElement>

export function TextInput({ className, ...rest }: TextInputProps) {
  const classes = [styles.input, className].filter(Boolean).join(' ')
  return <input className={classes} {...rest} />
}

export function FormError({ message }: { message?: string }) {
  if (!message) return null
  return <div className={styles.error}>{message}</div>
}
