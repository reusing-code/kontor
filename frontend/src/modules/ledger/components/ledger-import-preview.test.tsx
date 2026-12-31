import { describe, expect, it } from "vitest"
import { screen } from "@testing-library/react"
import { LedgerImportPreviewTable } from "@/modules/ledger/components/ledger-import-preview"
import type { LedgerPreviewResult } from "@/modules/ledger/types"
import { renderWithProviders } from "@/test/render"

const transactions = (count: number): LedgerPreviewResult["transactions"] =>
  Array.from({ length: count }, (_, i) => ({
    row: { bookingDate: "2026-10-30", amountMinor: -100 - i, currency: "EUR", counterpartyName: `Shop ${i + 1}` },
    fingerprint: `fp-${i}`,
    isDuplicate: false,
    reviewStatus: "needsReview",
    categorizationSource: "none",
  }))

// Counted without role queries, which are slow over hundreds of rows.
const rowCount = () => document.querySelectorAll("tbody tr").length

describe("LedgerImportPreviewTable", () => {
  it("shows the rows in steps of 200", async () => {
    const { user } = renderWithProviders(<LedgerImportPreviewTable transactions={transactions(450)} />)

    expect(rowCount()).toBe(200)
    expect(screen.getByText("Showing 200 of 450 rows")).toBeInTheDocument()

    await user.click(screen.getByText("Show 200 more"))
    expect(rowCount()).toBe(400)
    expect(screen.getByText("Showing 400 of 450 rows")).toBeInTheDocument()

    await user.click(screen.getByText("Show 50 more"))
    expect(rowCount()).toBe(450)
    expect(screen.getByText("Shop 450")).toBeInTheDocument()
    expect(screen.queryByText(/^Show \d+ more$/)).toBeNull()
  })

  it("shows a small file completely and without the hint", () => {
    renderWithProviders(<LedgerImportPreviewTable transactions={transactions(200)} />)

    expect(rowCount()).toBe(200)
    expect(screen.queryByText(/^Showing/)).toBeNull()
  })
})
