import { describe, expect, it } from "vitest"
import { screen, waitFor, within } from "@testing-library/react"
import { PurchasesDashboardPage } from "@/modules/purchases/routes/purchases.index"
import { mockApi } from "@/test/api-mock"
import { renderWithProviders } from "@/test/render"

describe("PurchasesDashboardPage import", () => {
  it("posts the file and shows the created count and the row errors", async () => {
    const api = mockApi({
      "GET /modules/purchases/categories": [],
      "GET /purchases/summary": { categories: [] },
      "POST /purchases/import": { created: 2, errors: [{ row: 3, error: "price must not be negative" }] },
    })
    const { user } = renderWithProviders(<PurchasesDashboardPage />)

    await user.click(screen.getByRole("button", { name: "Import" }))
    const dialog = await screen.findByRole("dialog", { name: "Import Purchases" })
    await user.click(within(dialog).getByRole("button", { name: "JSON Format Specification" }))
    expect(within(dialog).getByText(/POST \/api\/v1\/purchases\/import/)).toBeInTheDocument()

    const file = new File(['[{"category":"Kitchen","itemName":"Kettle"}]'], "purchases.json", { type: "application/json" })
    await user.upload(dialog.querySelector<HTMLInputElement>('input[type="file"]')!, file)
    await user.click(within(dialog).getByRole("button", { name: "Upload" }))

    expect(await within(dialog).findByText("2 entries created.")).toBeInTheDocument()
    expect(within(dialog).getByText("Row 3: price must not be negative")).toBeInTheDocument()
    const calls = api.callsTo("POST", "/purchases/import")
    expect(calls).toHaveLength(1)
    const sent = calls[0].form?.get("file")
    expect(sent).toBeInstanceOf(File)
    expect((sent as File).name).toBe("purchases.json")
    await waitFor(() => expect(api.callsTo("GET", "/modules/purchases/categories")).toHaveLength(2))
  })
})
