import { describe, expect, it, vi } from "vitest"
import { screen, waitFor, within } from "@testing-library/react"
import { indexRoute } from "@/routes/index"
import { apiError, mockApi, pageOf } from "@/test/api-mock"
import { layoutRoutes, renderRoute } from "@/test/router"

const main = () => within(screen.getByRole("main"))

// The first test of a lazy page also waits for its chunk (Recharts).
const chunkTimeout = { timeout: 4000 }

async function expectNotFound() {
  expect(await main().findByRole("heading", { name: "Page not found" }, chunkTimeout)).toBeInTheDocument()
  expect(main().getByRole("link", { name: "Go to the home page" })).toHaveAttribute("href", "/")
  // the layout is still there
  expect(screen.getByRole("link", { name: "Kontor" })).toBeInTheDocument()
  expect(screen.getByRole("button", { name: "Logout" })).toBeInTheDocument()
}

describe("unknown URL", () => {
  it.each(["/nowhere", "/ledger/nowhere", "/contracts/a/b/c"])("shows the not-found page inside the layout for %s", async (path) => {
    mockApi(layoutRoutes)
    await renderRoute(path)

    await expectNotFound()
    expect(document.title).toBe("Page not found - Kontor")
  })
})

const pages = [
  { name: "transaction", path: "/ledger/transactions/x", endpoint: "GET /ledger/transactions/x" },
  { name: "contract", path: "/contracts/x", endpoint: "GET /contracts/x" },
  { name: "purchase", path: "/purchases/x", endpoint: "GET /purchases/x" },
  { name: "contract category", path: "/contracts/categories/x", endpoint: "GET /modules/contracts/categories/x", others: { "GET /categories/x/contracts?limit=all": pageOf([]) } },
  { name: "vehicle", path: "/auto/vehicles/x", endpoint: "GET /vehicles/x", others: { "GET /vehicles/x/costs?limit=all": pageOf([]), "GET /vehicles/x/summary": undefined } },
  { name: "vehicle statistics", path: "/auto/vehicles/x/statistics", endpoint: "GET /vehicles/x", others: { "GET /vehicles/x/summary": undefined } },
  { name: "ledger account", path: "/ledger/accounts/x", endpoint: "GET /ledger/accounts/x", others: { "GET /ledger/accounts/x/transactions": { items: [], offset: 0, total: 0 }, "GET /ledger/categories": [] } },
]

describe("page of an entry", () => {
  it.each(pages)("shows not-found for a missing $name", async ({ path, endpoint, others }) => {
    mockApi({ ...layoutRoutes, ...others, [endpoint]: apiError(404, "not found") })
    await renderRoute(path)

    await expectNotFound()
    expect(main().queryByText("Loading...")).toBeNull()
  })

  it.each(pages)("shows the error of the $name and asks again on Retry", async ({ path, endpoint, others }) => {
    const api = mockApi({ ...layoutRoutes, ...others, [endpoint]: apiError(500, "disk full") })
    const { user } = await renderRoute(path)

    expect(await main().findByRole("heading", { name: "This page could not be loaded" }, chunkTimeout)).toBeInTheDocument()
    expect(main().getByText("disk full")).toBeInTheDocument()
    const [method, apiPath] = endpoint.split(" ")
    expect(api.callsTo(method, apiPath)).toHaveLength(1)

    await user.click(main().getByRole("button", { name: "Retry" }))
    await waitFor(() => expect(api.callsTo(method, apiPath)).toHaveLength(2))
  })

  it("shows the entry after a successful Retry and keeps it when a later refetch fails", async () => {
    const contract = {
      id: "x", categoryId: "cat", name: "Internet", billingInterval: "monthly", startDate: "2026-01-01",
      minimumDurationMonths: 0, extensionDurationMonths: 0, noticePeriodMonths: 0, createdAt: "2026-01-01T00:00:00Z", updatedAt: "2026-01-01T00:00:00Z",
    }
    const api = mockApi({ ...layoutRoutes, "GET /contracts/x": apiError(500, "disk full") })
    const { user, queryClient } = await renderRoute("/contracts/x")

    api.routes["GET /contracts/x"] = contract
    await user.click(await main().findByRole("button", { name: "Retry" }))
    expect(await main().findByRole("heading", { name: "Internet" })).toBeInTheDocument()

    api.routes["GET /contracts/x"] = apiError(500, "disk full")
    await queryClient.refetchQueries({ queryKey: ["contracts", "detail", "x"] })
    expect(api.callsTo("GET", "/contracts/x")).toHaveLength(3)
    expect(main().getByRole("heading", { name: "Internet" })).toBeInTheDocument()

    api.routes["GET /contracts/x"] = apiError(404, "not found")
    await queryClient.refetchQueries({ queryKey: ["contracts", "detail", "x"] })
    await expectNotFound()
  })
})

describe("error thrown by a page", () => {
  it("shows the error inside the layout and renders the page again on Retry", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {})
    vi.spyOn(console, "warn").mockImplementation(() => {})
    const component = indexRoute.options.component
    let broken = true
    indexRoute.update({
      component: () => {
        if (broken) throw new Error("render failed")
        return <p>Home again</p>
      },
    })
    try {
      mockApi(layoutRoutes)
      const { user } = await renderRoute("/")

      expect(await main().findByText("render failed")).toBeInTheDocument()
      expect(screen.getByRole("button", { name: "Logout" })).toBeInTheDocument()

      broken = false
      await user.click(main().getByRole("button", { name: "Retry" }))
      expect(await main().findByText("Home again")).toBeInTheDocument()
    } finally {
      indexRoute.update({ component })
    }
  })
})

describe("deleting the shown ledger account", () => {
  it("leaves to the ledger dashboard without showing not-found", async () => {
    const at = "2026-11-01T10:00:00Z"
    const account = { id: "x", name: "Giro", bank: "DKB", currency: "EUR", createdAt: at, updatedAt: at }
    let finishRefetch = () => {}
    const api = mockApi({
      ...layoutRoutes,
      "GET /ledger/accounts/x": account,
      "GET /ledger/accounts/x/transactions": { items: [], offset: 0, total: 0 },
      "GET /ledger/accounts/x/delete-summary": { transactions: 0, imports: 0, references: 0, transfers: 0, emailOrders: 0, bankAccounts: [] },
      "GET /ledger/categories": [],
      "DELETE /ledger/accounts/x": () => {
        api.routes["GET /ledger/accounts/x"] = apiError(404, "not found")
        // keeps the delete's refetch open, so the page stays while the account is gone
        api.routes["GET /ledger/categories"] = () => new Promise((resolve) => { finishRefetch = () => resolve([]) })
        return undefined
      },
    })
    const { user, router } = await renderRoute("/ledger/accounts/x")

    await user.click(await main().findByRole("button", { name: "Delete account" }))
    const confirm = within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Delete account" })
    await waitFor(() => expect(confirm).toBeEnabled())
    await user.click(confirm)

    await waitFor(() => expect(api.callsTo("GET", "/ledger/accounts/x").length).toBeGreaterThan(1))
    await new Promise((resolve) => setTimeout(resolve, 20))
    expect(screen.queryByText("Page not found")).toBeNull()

    finishRefetch()
    await waitFor(() => expect(router.state.location.pathname).toBe("/ledger"))
  })
})
