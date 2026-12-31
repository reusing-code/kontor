import { describe, expect, it } from "vitest"
import { screen, waitFor, within } from "@testing-library/react"
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider } from "@tanstack/react-router"
import { apiError, mockApi } from "@/test/api-mock"
import { renderWithProviders } from "@/test/render"
import { errorToasts } from "@/test/toasts"
import type { LedgerTransaction } from "@/modules/ledger/types"
import { useLedgerReviewCount } from "@/modules/ledger/hooks/use-ledger-review"
import { useAllLedgerTransactions } from "@/modules/ledger/hooks/use-ledger-transactions"
import { LedgerTransactionPage } from "@/modules/ledger/routes/ledger.transactions.$transactionId"

const at = "2026-11-01T10:00:00Z"
const txn: LedgerTransaction = {
  id: "t1", accountId: "giro", bookingDate: "2026-11-02", amountMinor: -17235, currency: "EUR", counterpartyName: "Marktkauf",
  reviewStatus: "confirmed", categorizationSource: "manual", sourceType: "dkb.csv", importBatchId: "batch", fingerprint: "fp", createdAt: at, updatedAt: at,
  references: [{ type: "contract", targetId: "c0000000-0000-4000-8000-000000000001" }],
  transferPairTransactionId: "t2",
  emailOrderIds: ["o1", "o2"],
}

// The list the user came from, with the queries a delete has to refresh.
function List() {
  const { data } = useAllLedgerTransactions([], {}, 0)
  return <p>List with {data?.total ?? "?"} transactions</p>
}

function Layout() {
  useLedgerReviewCount()
  return <Outlet />
}

async function renderPage(history: string[], overrides: Record<string, unknown> = {}) {
  let rows = 2
  const api = mockApi({
    "GET /settings": { renewalDays: 30, reminderFrequency: "weekly", enabledModules: ["ledger"] },
    "GET /ledger/categories": [],
    "GET /ledger/email-orders": [],
    "GET /ledger/review-queue": { items: [], offset: 0, total: 0 },
    "GET /ledger/transactions": () => ({ items: [], offset: 0, total: rows }),
    "GET /ledger/transactions/t1": txn,
    "GET /ledger/transactions/t1/transfer-candidates": { items: [] },
    "GET /paperless/config": { configured: false },
    "DELETE /ledger/transactions/t1": () => {
      rows = 1
      return undefined
    },
    ...overrides,
  })
  const rootRoute = createRootRoute({ component: Layout })
  const routeTree = rootRoute.addChildren([
    createRoute({ getParentRoute: () => rootRoute, path: "/ledger/transactions", component: List }),
    createRoute({ getParentRoute: () => rootRoute, path: "/ledger/accounts/$accountId", component: () => null }),
    createRoute({ getParentRoute: () => rootRoute, path: "/ledger/transactions/$transactionId", component: LedgerTransactionPage }),
  ])
  const router = createRouter({ routeTree, history: createMemoryHistory({ initialEntries: history }) })
  const view = renderWithProviders(<RouterProvider router={router} />)
  await view.user.click(await screen.findByRole("button", { name: "Delete transaction" }))
  return { ...view, api, router, dialog: await screen.findByRole("alertdialog") }
}

describe("deleting a transaction", () => {
  it("says what goes with it and returns to the list the user came from", async () => {
    const { api, router, user, dialog } = await renderPage(["/ledger/transactions?page=2", "/ledger/transactions/t1"])

    expect(dialog).toHaveTextContent(/Marktkauf.*172\.35.*does not bring it back/)
    expect(within(dialog).getAllByRole("listitem").map((li) => li.textContent)).toEqual([
      "The link to 1 contract, purchase or vehicle is removed; the item itself stays.",
      "It is one side of an internal transfer; the other side goes back to review.",
      "The links of 2 email orders are removed; the orders can be linked again.",
    ])
    const reviewLoads = api.callsTo("GET", "/ledger/review-queue?limit=1").length

    await user.click(within(dialog).getByRole("button", { name: "Delete transaction" }))

    expect(await screen.findByText("List with 1 transactions")).toBeInTheDocument()
    expect(router.state.location.href).toBe("/ledger/transactions?page=2")
    expect(await screen.findByText("Transaction deleted.")).toBeInTheDocument()
    await waitFor(() => expect(api.callsTo("GET", "/ledger/review-queue?limit=1").length).toBe(reviewLoads + 1))
    expect(api.callsTo("DELETE", "/ledger/transactions/t1")).toHaveLength(1)
    expect(api.callsTo("GET", "/ledger/transactions/t1")).toHaveLength(1)
    expect(errorToasts()).toEqual([])
  })

  it("goes to the account when the page was opened directly", async () => {
    const { router, user, dialog } = await renderPage(["/ledger/transactions/t1"])
    await user.click(within(dialog).getByRole("button", { name: "Delete transaction" }))
    await waitFor(() => expect(router.state.location.pathname).toBe("/ledger/accounts/giro"))
  })

  it("stays on the page when the delete fails", async () => {
    const { router, user, dialog } = await renderPage(["/ledger/transactions", "/ledger/transactions/t1"], {
      "DELETE /ledger/transactions/t1": apiError(409, "try again"),
    })
    await user.click(within(dialog).getByRole("button", { name: "Delete transaction" }))
    await waitFor(() => expect(errorToasts()).toEqual(["try again"]))
    expect(router.state.location.pathname).toBe("/ledger/transactions/t1")
    expect(screen.getByRole("alertdialog")).toBeInTheDocument()
  })
})
