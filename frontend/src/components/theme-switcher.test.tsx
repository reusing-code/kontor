import { afterEach, describe, expect, it, vi } from "vitest"
import { act, screen } from "@testing-library/react"
import { ThemeProvider } from "next-themes"
import { ThemeSwitcher } from "@/components/theme-switcher"
import { renderWithProviders } from "@/test/render"

const root = document.documentElement

// matchMedia for the system theme, with a switch the test can flip.
function stubSystemTheme(initiallyDark: boolean) {
  let dark = initiallyDark
  const listeners = new Set<(query: { matches: boolean }) => void>()
  vi.stubGlobal("matchMedia", (media: string) => ({
    media,
    get matches() {
      return dark
    },
    addListener: (listener: (query: { matches: boolean }) => void) => listeners.add(listener),
    removeListener: (listener: (query: { matches: boolean }) => void) => listeners.delete(listener),
  }))
  return (next: boolean) => {
    dark = next
    act(() => listeners.forEach((listener) => listener({ matches: next })))
  }
}

function renderSwitcher() {
  return renderWithProviders(
    <ThemeProvider attribute="class" defaultTheme="system" enableSystem disableTransitionOnChange>
      <ThemeSwitcher />
    </ThemeProvider>,
  )
}

afterEach(() => {
  root.removeAttribute("class")
  root.removeAttribute("style")
})

describe("ThemeSwitcher", () => {
  it("sets the dark class and remembers the choice", async () => {
    stubSystemTheme(false)
    const { user } = renderSwitcher()
    expect(root).toHaveClass("light")

    await user.click(screen.getByRole("button", { name: "Theme" }))
    expect(screen.getByRole("menuitemradio", { name: "System" })).toBeChecked()
    await user.click(screen.getByRole("menuitemradio", { name: "Dark" }))

    expect(root).toHaveClass("dark")
    expect(root).not.toHaveClass("light")
    expect(root.style.colorScheme).toBe("dark")
    expect(localStorage.getItem("theme")).toBe("dark")
  })

  it("follows the system until a theme is chosen", async () => {
    const setSystemDark = stubSystemTheme(true)
    const { user } = renderSwitcher()
    expect(root).toHaveClass("dark")

    setSystemDark(false)
    expect(root).toHaveClass("light")

    await user.click(screen.getByRole("button", { name: "Theme" }))
    await user.click(screen.getByRole("menuitemradio", { name: "Light" }))
    setSystemDark(true)
    expect(root).toHaveClass("light")

    await user.click(screen.getByRole("button", { name: "Theme" }))
    await user.click(screen.getByRole("menuitemradio", { name: "System" }))
    expect(root).toHaveClass("dark")
    expect(localStorage.getItem("theme")).toBe("system")
  })
})
