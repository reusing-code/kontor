import { describe, expect, it } from "vitest"
import { screen, waitFor } from "@testing-library/react"
import { mockApi, pageOf } from "@/test/api-mock"
import { layoutRoutes, renderRoute } from "@/test/router"
import { ledgerKeys } from "@/modules/ledger/keys"
import type { LedgerTransaction } from "@/modules/ledger/types"

const at = "2026-11-01T10:00:00Z"
const transaction = (id: string, note: string): LedgerTransaction => ({
  id, accountId: "acc", bookingDate: "2026-11-02", amountMinor: -500, currency: "EUR", counterpartyName: id, note,
  reviewStatus: "confirmed", categorizationSource: "none", sourceType: "dkb.csv", importBatchId: "batch", fingerprint: id, createdAt: at, updatedAt: at,
})

describe("LedgerTransactionPage", () => {
  it("shows the note of the next transaction after typing on another one", async () => {
    const [first, second] = [transaction("txn-1", "first note"), transaction("txn-2", "second note")]
    mockApi({
      ...layoutRoutes,
      "GET /ledger/categories": [],
      "GET /ledger/email-orders": [],
      "GET /purchases?limit=all": pageOf([]),
      "GET /contracts?limit=all": pageOf([]),
      "GET /ledger/transactions/txn-1": first,
      "GET /ledger/transactions/txn-2": second,
      "GET /ledger/transactions/txn-1/transfer-candidates": { items: [] },
      "GET /ledger/transactions/txn-2/transfer-candidates": { items: [] },
    })
    const { user, router, queryClient } = await renderRoute("/ledger/transactions/txn-1")
    const note = () => screen.getByRole("textbox", { name: "Note" })
    await waitFor(() => expect(note()).toHaveValue("first note"))
    await user.type(note(), " typed")

    // cached, so the page switches without a loading state in between
    queryClient.setQueryData(ledgerKeys.transaction("txn-2"), second)
    await router.navigate({ to: "/ledger/transactions/$transactionId", params: { transactionId: "txn-2" } })

    await waitFor(() => expect(note()).toHaveValue("second note"))
    expect(screen.queryByText("Unsaved changes")).toBeNull()
  })
})
