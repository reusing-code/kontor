import { useState, type ReactNode } from "react"
import { describe, expect, it, vi } from "vitest"
import { screen, within } from "@testing-library/react"
import { renderWithProviders } from "@/test/render"
import { mockApi } from "@/test/api-mock"
import type { TableSort } from "@/lib/table-sort"
import type { Contract } from "@/modules/contracts/types"
import { ContractsTable } from "@/modules/contracts/components/contracts-table"

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  Link: ({ children, to, ...props }: { children: ReactNode; to: string }) => <a href={to} {...props}>{children}</a>,
}))

const at = "2026-11-01T10:00:00Z"

function contract(id: string, name: string): Contract {
  return {
    id, categoryId: "cat-1", name, billingInterval: "monthly", startDate: "2026-01-01",
    minimumDurationMonths: 12, extensionDurationMonths: 12, noticePeriodMonths: 1,
    paperlessUrl: "https://paperless.example/documents/1", createdAt: at, updatedAt: at,
  }
}

function rowOf(name: string) {
  return screen.getByText(name).closest("tr")!
}

describe("ContractsTable paperless indicator", () => {
  it("links to the contract page and replaces the legacy paperless link when documents are linked", async () => {
    mockApi({
      "GET /paperless/config": { configured: true },
      "GET /paperless/links/contract": [
        { entityType: "contract", entityId: "c-1", documentId: 3, title: "Contract PDF", entityUrl: "https://kontor.example/x", createdAt: at },
      ],
    })
    renderWithProviders(
      <ContractsTable contracts={[contract("c-1", "Internet"), contract("c-2", "Phone")]} onEdit={vi.fn()} onDelete={vi.fn()} />,
    )

    const indicator = await within(rowOf("Internet")).findByRole("link", { name: "1 linked paperless document" })
    expect(indicator).toHaveAttribute("href", "/contracts/c-1")
    expect(indicator).toHaveAttribute("title", "Contract PDF")
    expect(within(rowOf("Internet")).queryByTitle("Paperless URL")).toBeNull()

    expect(within(rowOf("Phone")).queryByRole("link", { name: /linked paperless/ })).toBeNull()
    expect(within(rowOf("Phone")).getByTitle("Paperless URL")).toBeInTheDocument()
  })
})

function SortedTable({ contracts, initial }: { contracts: Contract[]; initial?: TableSort }) {
  const [sort, setSort] = useState(initial)
  return <ContractsTable contracts={contracts} onEdit={vi.fn()} onDelete={vi.fn()} sorting={{ sort, onSortChange: setSort }} />
}

const contractNames = () => screen.getAllByRole("link").map((link) => link.textContent)

describe("ContractsTable sorting", () => {
  const contracts = [
    { ...contract("c-1", "Internet"), paperlessUrl: undefined, price: 15 },
    { ...contract("c-2", "Phone"), paperlessUrl: undefined, price: 120, billingInterval: "yearly" as const },
    { ...contract("c-3", "Gym"), paperlessUrl: undefined },
  ]

  it("sorts ascending on the first click and descending on the second", async () => {
    mockApi({ "GET /paperless/config": { configured: false } })
    const { user } = renderWithProviders(<SortedTable contracts={contracts} />)
    const header = screen.getByRole("columnheader", { name: "Price" })

    expect(contractNames()).toEqual(["Internet", "Phone", "Gym"])
    expect(header).toHaveAttribute("aria-sort", "none")

    await user.click(within(header).getByRole("button", { name: "Price" }))
    expect(contractNames()).toEqual(["Phone", "Internet", "Gym"])
    expect(header).toHaveAttribute("aria-sort", "ascending")

    await user.click(within(header).getByRole("button", { name: "Price" }))
    expect(contractNames()).toEqual(["Internet", "Phone", "Gym"])
    expect(header).toHaveAttribute("aria-sort", "descending")

    await user.click(screen.getByRole("button", { name: "Contract Name" }))
    expect(contractNames()).toEqual(["Gym", "Internet", "Phone"])
    expect(header).toHaveAttribute("aria-sort", "none")
    expect(screen.getByRole("columnheader", { name: "Contract Name" })).toHaveAttribute("aria-sort", "ascending")
  })

  it("sorts by every data column and not by the links", () => {
    mockApi({ "GET /paperless/config": { configured: false } })
    renderWithProviders(<SortedTable contracts={contracts} />)

    const sortable = screen.getAllByRole("columnheader").filter((header) => header.hasAttribute("aria-sort"))
    expect(sortable.map((header) => header.textContent)).toEqual([
      "Contract Name", "Product", "Company", "Price", "Start Date", "Earliest cancellation",
    ])
  })

  it("keeps the given order without sorting and has no sortable headers", () => {
    mockApi({ "GET /paperless/config": { configured: false } })
    renderWithProviders(<ContractsTable contracts={contracts} onEdit={vi.fn()} onDelete={vi.fn()} />)

    expect(contractNames()).toEqual(["Internet", "Phone", "Gym"])
    for (const header of screen.getAllByRole("columnheader")) {
      expect(header).not.toHaveAttribute("aria-sort")
      expect(within(header).queryByRole("button")).toBeNull()
    }
  })
})
