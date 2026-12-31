import { useEffect, useEffectEvent, useState, type ComponentProps } from "react"
import { Input } from "@/components/ui/input"

const commitDelay = 300

interface DebouncedInputProps<T extends string | number> extends Omit<ComponentProps<typeof Input>, "value" | "onChange"> {
  // the value in use; undefined = empty field
  value: T | undefined
  format: (value: T) => string
  // undefined = empty, null = not usable: it stays in the field, marked as
  // invalid, and the value in use is kept
  parse: (text: string) => T | undefined | null
  onCommit: (value: T | undefined) => void
}

// DebouncedInput reports what was typed once typing pauses. The field keeps
// the text as typed when its own value comes back (e.g. through the URL); any
// other new value replaces the text and drops what was not reported yet.
export function DebouncedInput<T extends string | number>({ value, format, parse, onCommit, ...props }: DebouncedInputProps<T>) {
  const toText = (v: T | undefined) => (v === undefined ? "" : format(v))
  const [text, setText] = useState(() => toText(value))
  const [committed, setCommitted] = useState(value)
  const [prevValue, setPrevValue] = useState(value)
  if (value !== prevValue) {
    setPrevValue(value)
    if (value !== committed) {
      setCommitted(value)
      setText(toText(value))
    }
  }

  const parsed = parse(text)
  const commit = useEffectEvent((next: T | undefined) => {
    setCommitted(next)
    onCommit(next)
  })
  useEffect(() => {
    if (parsed === null || parsed === committed) return
    const handle = setTimeout(() => commit(parsed), commitDelay)
    return () => clearTimeout(handle)
  }, [parsed, committed])

  return <Input {...props} value={text} aria-invalid={parsed === null} onChange={(event) => setText(event.target.value)} />
}
