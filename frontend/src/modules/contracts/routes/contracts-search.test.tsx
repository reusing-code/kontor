import { describe, expect, it } from "vitest"
import { screen, waitFor, within } from "@testing-library/react"
import type { Contract } from "@/modules/contracts/types"
import { mockApi, pageOf } from "@/test/api-mock"
import { layoutRoutes, renderRoute } from "@/test/router"

const at = "2026-05-01T08:00:00Z"
const category = (id: string, name: string) => ({ id, name, createdAt: at, updatedAt: at })
const contract = (id: string, name: string, cancellationDate: string): Contract => ({
  id, categoryId: "cat-1", name, company: `${name} AG`, billingInterval: "monthly", startDate: "2026-01-01",
  minimumDurationMonths: 0, extensionDurationMonths: 0, noticePeriodMonths: 0, cancellationDate, createdAt: at, updatedAt: at,
})
const contracts = [
  contract("c-1", "Phone", "2027-02-01"),
  contract("c-2", "Internet", "2027-03-01"),
  contract("c-3", "Gym", "2027-04-01"),
]

function mockContracts() {
  return mockApi({
    ...layoutRoutes,
    "GET /modules/contracts/categories": [category("cat-1", "Household"), category("cat-2", "Work")],
    "GET /modules/contracts/categories/cat-1": category("cat-1", "Household"),
    "GET /modules/contracts/categories/cat-2": category("cat-2", "Work"),
    "GET /categories/cat-1/contracts?limit=all": pageOf(contracts),
    "GET /categories/cat-2/contracts?limit=all": pageOf([contract("c-4", "Server", "2027-05-01")]),
    "GET /contracts/upcoming-renewals": contracts,
    "GET /contracts/summary": { totalContracts: 0, totalMonthlyAmount: 0, totalYearlyAmount: 0, categories: [] },
  })
}

const main = () => within(screen.getByRole("main"))
const rows = () => main().queryAllByRole("link").map((link) => link.textContent)

describe("contract category search params", () => {
  it("applies the filter and the sort of the URL on load", async () => {
    mockContracts()
    await renderRoute("/contracts/categories/cat-1?sort=name&dir=desc&q=n")

    await waitFor(() => expect(rows()).toEqual(["Phone", "Internet"]))
    expect(main().getByRole("searchbox")).toHaveValue("n")
    expect(main().getByRole("columnheader", { name: "Contract Name" })).toHaveAttribute("aria-sort", "descending")
  })

  it("writes the typed filter and the sort without a history entry per change", async () => {
    mockContracts()
    const { user, router } = await renderRoute("/contracts/categories/cat-1")
    await waitFor(() => expect(rows()).toEqual(["Gym", "Internet", "Phone"]))

    await user.type(main().getByRole("searchbox"), "phone 24")
    expect(main().getByRole("searchbox")).toHaveValue("phone 24")
    await waitFor(() => expect(router.state.location.search).toEqual({ q: "phone 24" }))
    await user.clear(main().getByRole("searchbox"))
    await user.click(main().getByRole("button", { name: "Company" }))

    await waitFor(() => expect(router.state.location.search).toEqual({ sort: "company" }))
    expect(router.history.length).toBe(1)
  })

  it("clears the filter through the sidebar link of the category and does not carry it to another one", async () => {
    mockContracts()
    const { user } = await renderRoute("/contracts/categories/cat-1?q=phone")
    await waitFor(() => expect(rows()).toEqual(["Phone"]))

    await user.click(screen.getByRole("link", { name: "Household" }))
    await waitFor(() => expect(rows()).toEqual(["Gym", "Internet", "Phone"]))
    expect(main().getByRole("searchbox")).toHaveValue("")

    await user.type(main().getByRole("searchbox"), "gym")
    await user.click(screen.getByRole("link", { name: "Work" }))
    await waitFor(() => expect(rows()).toEqual(["Server"]))
    expect(main().getByRole("searchbox")).toHaveValue("")
  })
})

describe("upcoming renewals", () => {
  it("keeps the server order until a header is clicked", async () => {
    mockContracts()
    const { user, router } = await renderRoute("/contracts/upcoming-renewals?q=phone")
    await waitFor(() => expect(rows()).toEqual(["Phone", "Internet", "Gym"]))

    await user.click(main().getByRole("button", { name: "Contract Name" }))
    await waitFor(() => expect(rows()).toEqual(["Gym", "Internet", "Phone"]))
    expect(router.state.location.search).toEqual({ sort: "name" })
  })

  it("has no sortable headers in the dashboard preview", async () => {
    mockContracts()
    await renderRoute("/contracts")

    const headers = await main().findAllByRole("columnheader")
    expect(headers.some((header) => header.hasAttribute("aria-sort"))).toBe(false)
    expect(rows()).toEqual(expect.arrayContaining(["Phone", "Internet", "Gym"]))
  })
})
