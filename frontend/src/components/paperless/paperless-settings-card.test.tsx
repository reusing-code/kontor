import { describe, expect, it } from "vitest"
import { screen, waitFor, within } from "@testing-library/react"
import { renderWithProviders } from "@/test/render"
import { errorToasts } from "@/test/toasts"
import { apiError, mockApi } from "@/test/api-mock"
import { PaperlessSettingsCard } from "@/components/paperless/paperless-settings-card"

const baseRoutes = {
  "GET /paperless/config": { configured: true, baseUrl: "https://paperless.example" },
  "GET /capabilities": { llm: false, llmVision: false, bankImport: false },
}

describe("PaperlessSettingsCard connection test", () => {
  it("shows a successful test inline next to the toast", async () => {
    mockApi({ ...baseRoutes, "POST /paperless/config/test": { ok: true } })
    const { user } = renderWithProviders(<PaperlessSettingsCard />)

    await user.click(await screen.findByRole("button", { name: "Test connection" }))

    const form = screen.getByRole("button", { name: "Save" }).closest("form")!
    expect(await within(form).findByRole("status")).toHaveTextContent("Connection to paperless succeeded")
    expect(within(form).queryByRole("alert")).toBeNull()
  })

  it("shows a failed test inline with the server's message", async () => {
    mockApi({ ...baseRoutes, "POST /paperless/config/test": apiError(502, "paperless answered 401") })
    const { user } = renderWithProviders(<PaperlessSettingsCard />)

    await user.click(await screen.findByRole("button", { name: "Test connection" }))

    const form = screen.getByRole("button", { name: "Save" }).closest("form")!
    expect(await within(form).findByRole("alert")).toHaveTextContent("Connection failed: paperless answered 401")
    expect(within(form).queryByRole("status")).toBeNull()
    await waitFor(() => expect(errorToasts()).toEqual(["Connection failed: paperless answered 401"]))
  })

  it("clears the result when the connection is edited", async () => {
    mockApi({ ...baseRoutes, "POST /paperless/config/test": { ok: true } })
    const { user } = renderWithProviders(<PaperlessSettingsCard />)

    await user.click(await screen.findByRole("button", { name: "Test connection" }))
    const form = (await screen.findByRole("button", { name: "Save" })).closest("form")!
    expect(await within(form).findByText("Connection to paperless succeeded")).toBeInTheDocument()

    await user.type(screen.getByLabelText("Base URL"), "/")

    expect(within(form).queryByText("Connection to paperless succeeded")).toBeNull()
  })
})

describe("PaperlessSettingsCard remove", () => {
  it("removes the connection after asking", async () => {
    const api = mockApi({ ...baseRoutes, "DELETE /paperless/config": undefined })
    const { user } = renderWithProviders(<PaperlessSettingsCard />)

    await user.click(await screen.findByRole("button", { name: "Remove connection" }))
    const confirm = await screen.findByRole("alertdialog")
    expect(confirm).toHaveTextContent("Remove the paperless connection?")
    expect(api.callsTo("DELETE", "/paperless/config")).toHaveLength(0)

    await user.click(within(confirm).getByRole("button", { name: "Remove connection" }))
    expect(await screen.findByText("Paperless connection removed")).toBeInTheDocument()
    expect(api.callsTo("DELETE", "/paperless/config")).toHaveLength(1)
    await waitFor(() => expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument())
  })

  it("deletes the document links only when that is ticked, and never as a leftover choice", async () => {
    const api = mockApi({ ...baseRoutes, "DELETE /paperless/config": undefined })
    const { user } = renderWithProviders(<PaperlessSettingsCard />)
    const open = async () => {
      await user.click(await screen.findByRole("button", { name: "Remove connection" }))
      return within(await screen.findByRole("alertdialog"))
    }

    let dialog = await open()
    expect(dialog.getByRole("checkbox")).not.toBeChecked()
    await user.click(dialog.getByRole("checkbox", { name: /^Also delete all document links/ }))
    await user.click(dialog.getByRole("button", { name: "Cancel" }))
    await waitFor(() => expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument())

    dialog = await open()
    expect(dialog.getByRole("checkbox")).not.toBeChecked()
    await user.click(dialog.getByRole("checkbox"))
    await user.click(dialog.getByRole("button", { name: "Remove connection and links" }))
    expect(await screen.findByText("Paperless connection and all document links removed")).toBeInTheDocument()
    expect(api.calls.filter((c) => c.method === "DELETE").map((c) => c.path)).toEqual(["/paperless/config?purge=true"])
  })

  it("sends nothing when removing is cancelled", async () => {
    const api = mockApi({ ...baseRoutes, "DELETE /paperless/config": undefined })
    const { user } = renderWithProviders(<PaperlessSettingsCard />)

    await user.click(await screen.findByRole("button", { name: "Remove connection" }))
    await user.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Cancel" }))

    await waitFor(() => expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument())
    expect(api.callsTo("DELETE", "/paperless/config")).toHaveLength(0)
  })
})
