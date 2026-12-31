import { describe, expect, it } from "vitest"
import { screen, waitFor, within } from "@testing-library/react"
import { apiError, mockApi } from "@/test/api-mock"
import { renderWithProviders } from "@/test/render"
import { errorToasts } from "@/test/toasts"
import { LedgerImportsList } from "@/modules/ledger/components/ledger-imports-list"
import { useLedgerImports } from "@/modules/ledger/hooks/use-ledger-imports"
import type { LedgerAccount, LedgerImportBatch } from "@/modules/ledger/types"

const at = "2026-11-01T10:00:00Z"
const accounts: LedgerAccount[] = [{ id: "giro", name: "Giro", bank: "DKB", currency: "EUR", createdAt: at, updatedAt: at }]
const batch = (id: string, overrides: Partial<LedgerImportBatch> = {}): LedgerImportBatch => ({
  id, accountId: "giro", sourceType: "dkb.csv", parserVersion: "1", filename: `${id}.csv`, fileSha256: id, status: "committed",
  totalRows: 3, importedRows: 3, duplicateRows: 0, errorRows: 0, createdAt: at, updatedAt: at, ...overrides,
})

function List() {
  const { data = [] } = useLedgerImports()
  return <LedgerImportsList imports={data} accounts={accounts} />
}

async function renderList(imports: LedgerImportBatch[], routes: Record<string, unknown> = {}) {
  let stored = imports
  const api = mockApi({
    "GET /ledger/imports": () => stored,
    "GET /ledger/imports/wrong/delete-summary": { transactions: 3, references: 1, transfers: 0, emailOrders: 0, reviewed: 2, split: 1 },
    "DELETE /ledger/imports/wrong": () => {
      stored = stored.filter((item) => item.id !== "wrong")
      return undefined
    },
    ...routes,
  })
  const view = renderWithProviders(<List />)
  await screen.findByText(`${imports[0].filename}`)
  return { ...view, api }
}

describe("LedgerImportsList", () => {
  it("shows what the undo deletes, undoes the import and refreshes the list", async () => {
    const { api, user } = await renderList([batch("wrong"), batch("other")])
    await user.click(screen.getByRole("button", { name: "Undo import of wrong.csv" }))

    const dialog = await screen.findByRole("alertdialog")
    expect(dialog).toHaveTextContent("Undo the import of wrong.csv into Giro?")
    await waitFor(() =>
      expect(within(dialog).queryAllByRole("listitem").map((li) => li.textContent)).toEqual([
        "3 transactions, with their categories, splits, notes and links",
        "2 of them are already reviewed",
        "1 of them is split",
        "1 link to a contract, purchase or vehicle (the item itself stays)",
      ]),
    )
    await user.click(within(dialog).getByRole("button", { name: "Undo import" }))

    expect(await screen.findByText("Import undone.")).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByText("wrong.csv")).toBeNull())
    expect(screen.getByText("other.csv")).toBeInTheDocument()
    expect(api.callsTo("DELETE", "/ledger/imports/wrong")).toHaveLength(1)
    expect(api.callsTo("GET", "/ledger/imports/wrong/delete-summary")).toHaveLength(1)
  })

  it("cannot be confirmed without the summary", async () => {
    const { user } = await renderList([batch("wrong")], { "GET /ledger/imports/wrong/delete-summary": apiError(404, "not found") })
    await user.click(screen.getByRole("button", { name: "Undo import of wrong.csv" }))
    const dialog = await screen.findByRole("alertdialog")
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("not found")
    expect(within(dialog).getByRole("button", { name: "Undo import" })).toBeDisabled()
  })

  it("keeps the dialog open and reloads the list when the undo fails", async () => {
    const { api, user } = await renderList([batch("wrong")], { "DELETE /ledger/imports/wrong": apiError(500, "internal error") })
    await user.click(screen.getByRole("button", { name: "Undo import of wrong.csv" }))
    const confirm = within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Undo import" })
    await waitFor(() => expect(confirm).toBeEnabled())
    await user.click(confirm)
    await waitFor(() => expect(errorToasts()).toEqual(["internal error"]))
    expect(screen.getByRole("alertdialog")).toBeInTheDocument()
    await waitFor(() => expect(api.callsTo("GET", "/ledger/imports")).toHaveLength(2))
  })

  it("marks incomplete imports and offers no undo for a bank sync", async () => {
    await renderList([batch("half", { status: "importing" }), batch("undo", { status: "undoing" }), batch("sync", { sourceType: "enablebanking", filename: "" })])
    expect(screen.getAllByText("Incomplete")).toHaveLength(2)
    expect(screen.getAllByRole("button").map((b) => b.getAttribute("aria-label"))).toEqual(["Undo import of half.csv", "Undo import of undo.csv"])
  })
})
