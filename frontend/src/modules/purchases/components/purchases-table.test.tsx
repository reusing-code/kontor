import { useState, type ReactNode } from "react"
import { describe, expect, it, vi } from "vitest"
import { screen, within } from "@testing-library/react"
import type { TableSort } from "@/lib/table-sort"
import { purchaseDefaultSort } from "@/modules/purchases/config/purchase-sort"
import { PurchasesTable } from "@/modules/purchases/components/purchases-table"
import type { Purchase } from "@/modules/purchases/types"
import { mockApi } from "@/test/api-mock"
import { renderWithProviders } from "@/test/render"

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  Link: ({ children, to }: { children: ReactNode; to: string }) => <a href={to}>{children}</a>,
}))

const at = "2026-11-01T10:00:00Z"
const purchase = (id: string, itemName: string, fields: Partial<Purchase>): Purchase => ({
  id, categoryId: "cat-1", itemName, createdAt: at, updatedAt: at, ...fields,
})

const purchases = [
  purchase("p-1", "Kettle", { price: 40, purchaseDate: "2026-03-01" }),
  purchase("p-2", "Desk", { price: 400, purchaseDate: "2026-09-01" }),
  purchase("p-3", "Übertopf", {}),
  purchase("p-4", "Toaster", { price: 100, purchaseDate: "2025-01-01" }),
]

function SortedTable({ initial }: { initial?: TableSort }) {
  const [sort, setSort] = useState(initial)
  return <PurchasesTable purchases={purchases} onEdit={vi.fn()} onDelete={vi.fn()} sorting={{ sort, onSortChange: setSort }} />
}

const names = () => screen.getAllByRole("link").map((link) => link.textContent)

describe("PurchasesTable sorting", () => {
  it("starts with the newest purchase and toggles by header", async () => {
    mockApi({ "GET /paperless/config": { configured: false } })
    const { user } = renderWithProviders(<SortedTable initial={purchaseDefaultSort} />)

    expect(names()).toEqual(["Desk", "Kettle", "Toaster", "Übertopf"])
    expect(screen.getByRole("columnheader", { name: "Purchase Date" })).toHaveAttribute("aria-sort", "descending")

    const price = screen.getByRole("columnheader", { name: "Price" })
    await user.click(within(price).getByRole("button"))
    expect(names()).toEqual(["Kettle", "Toaster", "Desk", "Übertopf"])
    expect(price).toHaveAttribute("aria-sort", "ascending")

    await user.click(within(price).getByRole("button"))
    expect(names()).toEqual(["Desk", "Toaster", "Kettle", "Übertopf"])
    expect(price).toHaveAttribute("aria-sort", "descending")
  })

  it("keeps the given order without sorting", () => {
    mockApi({ "GET /paperless/config": { configured: false } })
    renderWithProviders(<PurchasesTable purchases={purchases} onEdit={vi.fn()} onDelete={vi.fn()} />)

    expect(names()).toEqual(["Kettle", "Desk", "Übertopf", "Toaster"])
    expect(screen.queryByRole("button", { name: "Price" })).toBeNull()
  })
})
