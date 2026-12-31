import { useState } from "react"
import { describe, expect, it, vi } from "vitest"
import { act, render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { DebouncedInput } from "@/components/debounced-input"

// Amounts in cents: "1.5" is 150 and comes back as "1.50".
function setup(initial?: number) {
  const onCommit = vi.fn()
  let setValue!: (value: number | undefined) => void
  function Harness() {
    const [value, set] = useState(initial)
    setValue = set
    return (
      <DebouncedInput
        aria-label="amount"
        value={value}
        format={(cents) => (cents / 100).toFixed(2)}
        parse={(text) => (text === "" ? undefined : /^\d+(\.\d+)?$/.test(text) ? Math.round(Number(text) * 100) : null)}
        onCommit={(next) => {
          onCommit(next)
          set(next)
        }}
      />
    )
  }
  render(<Harness />)
  return { onCommit, user: userEvent.setup(), input: screen.getByLabelText("amount"), setValue: (value: number | undefined) => act(() => setValue(value)) }
}

const pause = () => act(() => new Promise((resolve) => setTimeout(resolve, 400)))

describe("DebouncedInput", () => {
  it("reports once typing pauses and keeps the text as typed", async () => {
    const { onCommit, user, input } = setup()
    await user.type(input, "1.5")
    expect(onCommit).not.toHaveBeenCalled()
    await waitFor(() => expect(onCommit).toHaveBeenCalledTimes(1))
    expect(onCommit).toHaveBeenCalledWith(150)
    expect(input).toHaveValue("1.5")

    await user.type(input, "5")
    await waitFor(() => expect(onCommit).toHaveBeenLastCalledWith(155))
    expect(input).toHaveValue("1.55")

    await user.clear(input)
    await waitFor(() => expect(onCommit).toHaveBeenLastCalledWith(undefined))
  })

  it("takes over a value from outside and drops unreported text", async () => {
    const { onCommit, user, input, setValue } = setup(100)
    expect(input).toHaveValue("1.00")
    await user.type(input, "7")
    setValue(300)
    expect(input).toHaveValue("3.00")
    await pause()
    expect(onCommit).not.toHaveBeenCalled()

    // the same value again after a change of its own
    await user.clear(input)
    await waitFor(() => expect(onCommit).toHaveBeenLastCalledWith(undefined))
    setValue(300)
    expect(input).toHaveValue("3.00")
  })

  it("marks unusable text and keeps the value in use", async () => {
    const { onCommit, user, input } = setup(100)
    await user.type(input, "x")
    expect(input).toBeInvalid()
    await pause()
    expect(onCommit).not.toHaveBeenCalled()
    expect(input).toHaveValue("1.00x")
  })
})
