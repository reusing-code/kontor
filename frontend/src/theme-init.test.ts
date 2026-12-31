import { afterEach, describe, expect, it, vi } from "vitest"

// index.html is read from disk like the stylesheet in palette.test.ts.
const fsModule = `node:${"fs"}`
const fs = (await import(/* @vite-ignore */ fsModule)) as { readFileSync(path: URL, encoding: "utf8"): string }
const here = import.meta.url
const html = fs.readFileSync(new URL("../index.html", here), "utf8")
const script = /<script>([\s\S]*?)<\/script>/.exec(html)?.[1] ?? ""

const root = document.documentElement

function run(stored: string | null, systemDark: boolean) {
  if (stored !== null) localStorage.setItem("theme", stored)
  vi.stubGlobal("matchMedia", () => ({ matches: systemDark }))
  // oxlint-disable-next-line no-eval -- runs the inline script the way the browser does
  window.eval(script)
}

afterEach(() => {
  root.removeAttribute("class")
  root.removeAttribute("style")
})

describe("theme script in index.html", () => {
  it.each([
    [null, true, "dark"],
    [null, false, "light"],
    ["system", true, "dark"],
    ["system", false, "light"],
    ["dark", false, "dark"],
    ["light", true, "light"],
  ])("with %s stored and a dark system %s sets %s", (stored, systemDark, theme) => {
    expect(script).toContain("prefers-color-scheme")
    run(stored, systemDark)

    expect(root.className).toBe(theme)
    expect(root.style.colorScheme).toBe(theme)
  })
})
