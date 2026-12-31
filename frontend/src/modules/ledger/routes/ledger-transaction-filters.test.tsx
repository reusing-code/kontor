import { describe, expect, it } from "vitest"
import { act, screen, waitFor, within } from "@testing-library/react"
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider } from "@tanstack/react-router"
import { mockApi, type ApiCall } from "@/test/api-mock"
import { renderWithProviders } from "@/test/render"
import type { LedgerAccount, LedgerCategory, LedgerTransaction } from "@/modules/ledger/types"
import { parseLedgerAccountSearch } from "@/modules/ledger/lib/account-search"
import { categoryPathSeparator } from "@/modules/ledger/lib/category-tree"
import { parseAllTransactionsSearch } from "@/modules/ledger/lib/transaction-filter"
import { LedgerAccountPage } from "@/modules/ledger/routes/ledger.accounts.$accountId"
import { LedgerAllTransactionsPage } from "@/modules/ledger/routes/ledger.transactions"

const at = "2026-11-01T10:00:00Z"
const accounts = ["giro", "savings"].map((id) => ({ id, name: `Account ${id}`, bank: "DKB", currency: "EUR", createdAt: at, updatedAt: at }) as LedgerAccount)
const categories = [
  { id: "living", name: "Living", createdAt: at, updatedAt: at },
  { id: "rent", name: "Rent", parentId: "living", createdAt: at, updatedAt: at },
] as LedgerCategory[]

const transactions = Array.from({ length: 150 }, (_, i) => ({
  id: `t${i + 1}`, accountId: "giro", bookingDate: "2026-11-01", amountMinor: -1000, currency: "EUR", counterpartyName: `Shop ${i + 1}`,
  reviewStatus: "confirmed", categorizationSource: "manual", sourceType: "dkb.csv", importBatchId: "batch", fingerprint: `fp-${i}`, createdAt: at, updatedAt: at,
}) as LedgerTransaction)

// Like the backend, but with only the text filter applied and a few rows per
// page, which keeps the tests fast.
function list(call: ApiCall) {
  const params = new URL(call.path, "http://x").searchParams
  const matches = transactions.filter((txn) => txn.counterpartyName?.toLowerCase().includes(params.get("q")?.toLowerCase() ?? ""))
  const offset = Number(params.get("offset"))
  const pageBalance = params.has("sort") ? undefined : { closingMinor: 5000, openingMinor: 4000 }
  return { items: matches.slice(offset, offset + 3), offset, total: matches.length, pageBalance }
}

async function renderAt(path: string) {
  const api = mockApi({
    "GET /ledger/accounts": accounts,
    "GET /ledger/accounts/giro": accounts[0],
    "GET /ledger/accounts/savings": accounts[1],
    "GET /ledger/categories": categories,
    "GET /ledger/transactions": list,
    "GET /ledger/accounts/giro/transactions": list,
    "GET /ledger/accounts/savings/transactions": list,
  })
  const rootRoute = createRootRoute({ component: Outlet })
  const routeTree = rootRoute.addChildren([
    createRoute({ getParentRoute: () => rootRoute, path: "/ledger/transactions", validateSearch: parseAllTransactionsSearch, component: LedgerAllTransactionsPage }),
    createRoute({ getParentRoute: () => rootRoute, path: "/ledger/accounts/$accountId", validateSearch: parseLedgerAccountSearch, component: LedgerAccountPage }),
    createRoute({ getParentRoute: () => rootRoute, path: "/ledger/transactions/$transactionId", component: () => null }),
  ])
  const router = createRouter({ routeTree, history: createMemoryHistory({ initialEntries: [path] }) })
  const view = renderWithProviders(<RouterProvider router={router} />)
  await screen.findByRole("group", { name: "Filter transactions" })
  await screen.findByText(/of \d+ transactions|No matching/)
  const lastRequest = () => {
    const call = api.calls.filter((c) => c.path.includes("/transactions?")).at(-1)
    return Object.fromEntries(new URL(call?.path ?? "", "http://x").searchParams)
  }
  return { ...view, api, router, lastRequest, search: () => router.state.location.search }
}

const firstPage = { limit: "100", offset: "0" }

describe.each(["/ledger/transactions", "/ledger/accounts/giro"])("the transaction filters on %s", (path) => {
  it("write the URL and the request, and start again at page 1", async () => {
    const { user, search, lastRequest } = await renderAt(`${path}?page=2`)
    expect(lastRequest()).toEqual({ limit: "100", offset: "100" })

    const choose = async (field: string, option: string) => {
      await user.click(screen.getByRole("combobox", { name: field }))
      await user.click(await screen.findByRole("option", { name: option }))
    }
    await choose("Category", "Rent")
    await waitFor(() => expect(lastRequest()).toEqual({ ...firstPage, categoryId: "rent" }))
    expect(search()).toEqual({ categoryId: "rent" })

    await choose("Category", "Uncategorized")
    await choose("Review state", "Needs review")
    await choose("Direction", "Outgoing")
    await choose("Sort by", "Largest amount")
    await user.type(screen.getByLabelText("Search"), "shop 1")
    await user.type(screen.getByLabelText("From"), "2026-03-01")
    await user.type(screen.getByLabelText("To"), "2026-03-31")
    await user.type(screen.getByLabelText("Amount from"), "12,5")
    await user.type(screen.getByLabelText("Amount to"), "1000.00")

    const filters = {
      uncategorized: true, reviewStatus: "needsReview", direction: "out", sort: "amount", q: "shop 1",
      dateFrom: "2026-03-01", dateTo: "2026-03-31", minAmount: 1250, maxAmount: 100000,
    }
    await waitFor(() => expect(search()).toEqual(filters))
    await waitFor(() =>
      expect(lastRequest()).toEqual({ ...firstPage, ...Object.fromEntries(Object.entries(filters).map(([name, value]) => [name, String(value)])) }),
    )
    expect(screen.getByLabelText("Amount from")).toHaveValue("12,5")
  }, 20_000)

  it("shows the filters of the URL and says when nothing matches", async () => {
    const { user, search } = await renderAt(`${path}?q=nothing&minAmount=1250&categoryId=rent&sort=counterparty`)
    expect(await screen.findByText("No matching transactions.")).toBeInTheDocument()
    expect(screen.getByLabelText("Search")).toHaveValue("nothing")
    expect(screen.getByLabelText("Amount from")).toHaveValue("12.50")
    expect(await screen.findByText(["Living", "Rent"].join(categoryPathSeparator))).toBeInTheDocument()

    await user.click(screen.getByRole("button", { name: "Clear filters" }))
    expect(await screen.findByText("Shop 1")).toBeInTheDocument()
    expect(search()).toEqual({ sort: "counterparty" })
    expect(screen.getByLabelText("Search")).toHaveValue("")
    expect(screen.getByLabelText("Amount from")).toHaveValue("")
    expect(screen.queryByRole("button", { name: "Clear filters" })).toBeNull()
  })

  it("follows back and forward without losing typed text", async () => {
    const { user, router, search, lastRequest } = await renderAt(path)
    const field = () => screen.getByLabelText("Search")
    await user.click((await screen.findAllByRole("button", { name: "Page 2" }))[0])
    await waitFor(() => expect(search()).toEqual({ page: 2 }))

    await user.type(field(), "shop ")
    await waitFor(() => expect(search()).toEqual({ q: "shop" }))
    expect(field()).toHaveValue("shop ")
    await user.type(field(), "15")
    await waitFor(() => expect(lastRequest()).toEqual({ ...firstPage, q: "shop 15" }))
    expect(field()).toHaveValue("shop 15")

    act(() => router.history.back())
    await waitFor(() => expect(search()).toEqual({}))
    await waitFor(() => expect(field()).toHaveValue(""))
    act(() => router.history.forward())
    await waitFor(() => expect(field()).toHaveValue("shop 15"))
    expect(search()).toEqual({ q: "shop 15" })
  })

  it("drops text that was not applied yet when the filters are cleared", async () => {
    const { user, search } = await renderAt(`${path}?direction=out`)
    await user.type(screen.getByLabelText("Search"), "rent")
    await user.click(screen.getByRole("button", { name: "Clear filters" }))
    await waitFor(() => expect(search()).toEqual({}))
    await act(() => new Promise((resolve) => setTimeout(resolve, 400)))
    expect(search()).toEqual({})
    expect(screen.getByLabelText("Search")).toHaveValue("")
  })
})

describe("the account selection", () => {
  it("is kept by a filter and cleared with the filters", async () => {
    const { user, api, search } = await renderAt('/ledger/transactions?accounts=["giro"]')
    await user.type(screen.getByLabelText("Search"), "shop")
    await waitFor(() => expect(search()).toEqual({ accounts: ["giro"], q: "shop" }))
    await waitFor(() => expect(api.calls.at(-1)?.path).toBe("/ledger/transactions?limit=100&offset=0&q=shop&accountId=giro"))

    await user.click(screen.getByRole("button", { name: "Clear filters" }))
    await waitFor(() => expect(search()).toEqual({}))
  })
})

describe("the account page", () => {
  it("shows the page balances only while the API sends them", async () => {
    const { user } = await renderAt("/ledger/accounts/giro")
    const row = await screen.findByText("Balance after these transactions")
    expect(within(row.closest("tr") as HTMLElement).getByText(/50\.00/)).toBeInTheDocument()

    await user.click(screen.getByRole("combobox", { name: "Sort by" }))
    await user.click(await screen.findByRole("option", { name: "Oldest first" }))
    await waitFor(() => expect(screen.queryByText("Balance after these transactions")).toBeNull())
    expect(screen.getByText("Shop 1")).toBeInTheDocument()
  })

  it("does not apply text typed for another account", async () => {
    const { user, router, search } = await renderAt("/ledger/accounts/giro")
    await user.type(screen.getByLabelText("Search"), "rent")
    await act(() => router.navigate({ to: "/ledger/accounts/$accountId", params: { accountId: "savings" } }))
    await screen.findByRole("heading", { name: "Account savings" })
    await act(() => new Promise((resolve) => setTimeout(resolve, 400)))
    expect(search()).toEqual({})
    expect(screen.getByLabelText("Search")).toHaveValue("")
  })
})
