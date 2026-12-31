import { useState, type ReactNode } from "react"
import { describe, expect, it, vi } from "vitest"
import { screen, waitFor, within } from "@testing-library/react"
import { CategoryItemsPage } from "@/components/category-items/category-items-page"
import { CategorySidebarSection } from "@/components/category-items/category-sidebar-section"
import type { CategoryItem, CategoryItemConfig } from "@/components/category-items/types"
import type { TableSearch } from "@/lib/table-sort"
import { contractItems } from "@/modules/contracts/config/category-items"
import { purchaseItems } from "@/modules/purchases/config/category-items"
import { mockApi, pageOf } from "@/test/api-mock"
import { renderWithProviders } from "@/test/render"

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  Link: ({ children, to, params }: { children: ReactNode; to: string; params?: Record<string, string> }) => (
    <a href={Object.entries(params ?? {}).reduce((path, [key, value]) => path.replace(`$${key}`, value), to)}>{children}</a>
  ),
  useMatchRoute: () => () => false,
}))

const categoryId = "22222222-2222-4222-8222-222222222222"
const itemId = "55555555-5555-4555-8555-555555555555"
const stamp = "2026-05-01T08:00:00Z"
const category = { id: categoryId, name: "Household", createdAt: stamp, updatedAt: stamp }
const base = { id: itemId, categoryId, createdAt: stamp, updatedAt: stamp }

// Holds the search params the route keeps in the URL.
function Page<T extends CategoryItem, F>({ config, initial = {} }: { config: CategoryItemConfig<T, F>; initial?: TableSearch }) {
  const [search, setSearch] = useState(initial)
  return (
    <>
      <CategoryItemsPage config={config} categoryId={categoryId} search={search} onSearchChange={setSearch} />
      <output data-testid="search">{JSON.stringify(search)}</output>
    </>
  )
}

const cases = [
  {
    kind: "contracts",
    render: () => <Page config={contractItems} />,
    item: { ...base, name: "Phone", billingInterval: "monthly", startDate: "2026-01-01", minimumDurationMonths: 12, extensionDurationMonths: 12, noticePeriodMonths: 1, customerPortalUrl: "https://portal.example" },
    name: "Phone",
    iconLink: { name: 'Open the customer portal of "Phone"', href: "https://portal.example" },
    create: "Add Contract",
    nameLabel: /Contract Name/,
    created: { name: "Internet", billingInterval: "monthly" },
    deleteConfirm: 'This will permanently delete the contract "Phone".',
  },
  {
    kind: "purchases",
    render: () => <Page config={purchaseItems} />,
    item: { ...base, itemName: "Kettle", purchaseDate: "2026-01-01", invoiceUrl: "https://shop.example/invoice" },
    name: "Kettle",
    iconLink: { name: 'Open the invoice of "Kettle"', href: "https://shop.example/invoice" },
    create: "Add Purchase",
    nameLabel: /Item Name/,
    created: { itemName: "Internet" },
    deleteConfirm: 'This will permanently delete the purchase "Kettle".',
  },
]

describe("CategoryItemsPage", () => {
  it.each(cases)("lists, creates and deletes $kind", async (c) => {
    const api = mockApi({
      [`GET /modules/${c.kind}/categories/${categoryId}`]: category,
      [`GET /categories/${categoryId}/${c.kind}?limit=all`]: pageOf([c.item]),
      [`POST /categories/${categoryId}/${c.kind}`]: (call: { body: object }) => ({ ...base, id: "new", ...call.body }),
      [`DELETE /${c.kind}/${itemId}`]: undefined,
    })
    const { user } = renderWithProviders(c.render())

    expect(await screen.findByRole("heading", { name: "Household" })).toBeInTheDocument()
    const link = await screen.findByRole("link", { name: c.name })
    expect(link).toHaveAttribute("href", `/${c.kind}/${itemId}`)

    await user.click(screen.getByRole("button", { name: c.create }))
    const dialog = await screen.findByRole("dialog", { name: c.create })
    await user.type(within(dialog).getByLabelText(c.nameLabel), "Internet")
    await user.click(within(dialog).getByRole("button", { name: "Save" }))
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument())
    const creates = api.callsTo("POST", `/categories/${categoryId}/${c.kind}`)
    expect(creates).toHaveLength(1)
    expect(creates[0].body).toMatchObject(c.created)
    await waitFor(() => expect(api.callsTo("GET", `/categories/${categoryId}/${c.kind}?limit=all`)).toHaveLength(2))

    const row = link.closest("tr")!
    expect(within(row).getByRole("link", { name: c.iconLink.name })).toHaveAttribute("href", c.iconLink.href)
    await user.click(within(row).getByRole("button", { name: `Actions for "${c.name}"` }))
    await user.click(await screen.findByRole("menuitem", { name: "Delete" }))
    const confirm = await screen.findByRole("alertdialog")
    expect(confirm).toHaveTextContent(c.deleteConfirm)
    expect(api.callsTo("DELETE", `/${c.kind}/${itemId}`)).toHaveLength(0)
    await user.click(within(confirm).getByRole("button", { name: "Delete" }))
    await waitFor(() => expect(api.callsTo("DELETE", `/${c.kind}/${itemId}`)).toHaveLength(1))
  })
})

const contracts = [
  { name: "Phone", company: "Telko AG", price: 15 },
  { name: "Internet", productName: "Fiber 500", company: "NetCo", price: 40 },
  { name: "Gym", price: 25 },
].map((fields, i) => ({ ...cases[0].item, id: `c-${i}`, customerPortalUrl: undefined, ...fields }))

const purchases = [
  { itemName: "Kettle", brand: "Bosch", dealer: "Teehaus", purchaseDate: "2025-02-01", price: 15 },
  { itemName: "Desk", type: "Furniture", purchaseDate: "2026-02-01" },
].map((fields, i) => ({ ...base, id: `p-${i}`, ...fields }))

const itemNames = () => screen.queryAllByRole("link").map((link) => link.textContent)

describe("CategoryItemsPage sort and filter", () => {
  function setup(initial?: TableSearch) {
    mockApi({
      [`GET /modules/contracts/categories/${categoryId}`]: category,
      [`GET /categories/${categoryId}/contracts?limit=all`]: pageOf(contracts),
    })
    return renderWithProviders(<Page config={contractItems} initial={initial} />)
  }

  it("filters by name, product and company in any case, but not by price", async () => {
    const { user } = setup()
    await screen.findByText("Phone")
    expect(itemNames()).toEqual(["Gym", "Internet", "Phone"])

    const filter = screen.getByRole("searchbox", { name: "Filter contracts" })
    await user.type(filter, "tELKO")
    expect(itemNames()).toEqual(["Phone"])
    expect(screen.getByTestId("search")).toHaveTextContent('{"q":"tELKO"}')

    await user.clear(filter)
    expect(itemNames()).toEqual(["Gym", "Internet", "Phone"])
    expect(screen.getByTestId("search")).toHaveTextContent("{}")

    await user.type(filter, "fiber")
    expect(itemNames()).toEqual(["Internet"])

    await user.clear(filter)
    await user.type(filter, "15")
    expect(itemNames()).toEqual([])
    expect(screen.getByText("No contract matches the filter.")).toBeInTheDocument()
    expect(screen.queryByText("No contracts in this category yet.")).toBeNull()
  })

  it("starts with the sort and filter it is given and keeps the filter when sorting", async () => {
    const { user } = setup({ sort: "price", dir: "desc", q: "n" })
    await screen.findByText("Phone")
    expect(itemNames()).toEqual(["Internet", "Phone"])

    await user.click(screen.getByRole("button", { name: "Contract Name" }))
    expect(itemNames()).toEqual(["Internet", "Phone"])
    expect(screen.getByTestId("search")).toHaveTextContent('{"q":"n"}')

    await user.click(screen.getByRole("button", { name: "Contract Name" }))
    expect(itemNames()).toEqual(["Phone", "Internet"])
    expect(screen.getByTestId("search")).toHaveTextContent('{"sort":"name","dir":"desc","q":"n"}')
  })

  it("filters purchases by item, type, brand and dealer, newest first", async () => {
    mockApi({
      [`GET /modules/purchases/categories/${categoryId}`]: category,
      [`GET /categories/${categoryId}/purchases?limit=all`]: pageOf(purchases),
    })
    const { user } = renderWithProviders(<Page config={purchaseItems} />)
    await screen.findByText("Kettle")
    expect(itemNames()).toEqual(["Desk", "Kettle"])

    const filter = screen.getByRole("searchbox", { name: "Filter purchases" })
    for (const [text, found] of [["bosch", ["Kettle"]], ["teeh", ["Kettle"]], ["furni", ["Desk"]], ["15", []]] as const) {
      await user.clear(filter)
      await user.type(filter, text)
      expect(itemNames()).toEqual(found)
    }
  })

  it("keeps the text for an empty category", async () => {
    mockApi({
      [`GET /modules/contracts/categories/${categoryId}`]: category,
      [`GET /categories/${categoryId}/contracts`]: [],
    })
    renderWithProviders(<Page config={contractItems} initial={{ q: "x" }} />)

    expect(await screen.findByText("No contracts in this category yet.")).toBeInTheDocument()
  })
})

describe("CategorySidebarSection", () => {
  it.each([
    ["contracts", "Contracts"],
    ["purchases", "Purchases"],
  ] as const)("links %s and each of its categories", async (kind, title) => {
    mockApi({ [`GET /modules/${kind}/categories`]: [category] })
    renderWithProviders(<CategorySidebarSection kind={kind} />)

    expect(screen.getByRole("link", { name: title })).toHaveAttribute("href", `/${kind}`)
    expect(await screen.findByRole("link", { name: "Household" })).toHaveAttribute("href", `/${kind}/categories/${categoryId}`)
  })
})
