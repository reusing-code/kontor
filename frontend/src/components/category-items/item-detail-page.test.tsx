import type { ReactNode } from "react"
import { describe, expect, it, vi } from "vitest"
import { screen, waitFor, within } from "@testing-library/react"
import { ItemDetailPage } from "@/components/category-items/item-detail-page"
import { contractItems } from "@/modules/contracts/config/category-items"
import { purchaseItems } from "@/modules/purchases/config/category-items"
import { contractKeys } from "@/modules/contracts/keys"
import { purchaseKeys } from "@/modules/purchases/keys"
import { mockApi } from "@/test/api-mock"
import { renderWithProviders } from "@/test/render"

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  Link: ({ children, to }: { children: ReactNode; to: string }) => <a href={to}>{children}</a>,
}))

const from = "22222222-2222-4222-8222-222222222222"
const to = "33333333-3333-4333-8333-333333333333"
const itemId = "55555555-5555-4555-8555-555555555555"
const stamp = "2026-05-01T08:00:00Z"
const categories = [
  { id: from, name: "Household", createdAt: stamp, updatedAt: stamp },
  { id: to, name: "Garden", createdAt: stamp, updatedAt: stamp },
]
const base = { id: itemId, categoryId: from, createdAt: stamp, updatedAt: stamp }

const cases = [
  {
    kind: "contracts" as const,
    render: () => <ItemDetailPage config={contractItems} itemId={itemId} />,
    keys: contractKeys,
    item: { ...base, name: "Phone", billingInterval: "monthly", startDate: "2026-01-01", minimumDurationMonths: 0, extensionDurationMonths: 0, noticePeriodMonths: 0 },
    name: "Phone",
    moved: "Contract moved.",
  },
  {
    kind: "purchases" as const,
    render: () => <ItemDetailPage config={purchaseItems} itemId={itemId} />,
    keys: purchaseKeys,
    item: { ...base, itemName: "Kettle" },
    name: "Kettle",
    moved: "Purchase moved.",
  },
]

describe("ItemDetailPage move", () => {
  it.each(cases)("moves a $kind item to another category", async (c) => {
    const api = mockApi({
      "GET /settings": { renewalDays: 30, reminderFrequency: "weekly", enabledModules: [c.kind] },
      "GET /paperless/config": { configured: false },
      [`GET /${c.kind}/${itemId}`]: c.item,
      [`GET /modules/${c.kind}/categories`]: categories,
      [`PUT /${c.kind}/${itemId}/category`]: { ...c.item, categoryId: to },
    })
    const { user, queryClient } = renderWithProviders(c.render())
    queryClient.setQueryData(c.keys.byCategory(from), [c.item])
    queryClient.setQueryData(c.keys.byCategory(to), [])

    expect(await screen.findByRole("heading", { name: c.name })).toBeInTheDocument()
    await user.click(screen.getByRole("button", { name: "Move to category" }))
    const dialog = await screen.findByRole("dialog", { name: "Move to another category" })
    const move = within(dialog).getByRole("button", { name: "Move" })
    const select = within(dialog).getByRole("combobox", { name: "Category" })
    await waitFor(() => expect(select).toHaveTextContent("Household"))
    expect(move).toBeDisabled()

    await user.click(select)
    await user.click(await screen.findByRole("option", { name: "Garden" }))
    await user.click(move)

    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument())
    const calls = api.callsTo("PUT", `/${c.kind}/${itemId}/category`)
    expect(calls).toHaveLength(1)
    expect(calls[0].body).toEqual({ categoryId: to })
    expect(await screen.findByText(c.moved)).toBeInTheDocument()
    expect(queryClient.getQueryState(c.keys.byCategory(from))?.isInvalidated).toBe(true)
    expect(queryClient.getQueryState(c.keys.byCategory(to))?.isInvalidated).toBe(true)
    // The category list (item counts) was open in the dialog and refetches.
    expect(api.callsTo("GET", `/modules/${c.kind}/categories`)).toHaveLength(2)
  })

  it("keeps the dialog open when the move fails", async () => {
    const api = mockApi({
      "GET /settings": { renewalDays: 30, reminderFrequency: "weekly", enabledModules: ["purchases"] },
      "GET /paperless/config": { configured: false },
      [`GET /purchases/${itemId}`]: { ...base, itemName: "Kettle" },
      "GET /modules/purchases/categories": categories,
    })
    const { user } = renderWithProviders(<ItemDetailPage config={purchaseItems} itemId={itemId} />)

    await user.click(await screen.findByRole("button", { name: "Move to category" }))
    const dialog = await screen.findByRole("dialog")
    await user.click(within(dialog).getByRole("combobox", { name: "Category" }))
    await user.click(await screen.findByRole("option", { name: "Garden" }))
    await user.click(within(dialog).getByRole("button", { name: "Move" }))

    await waitFor(() => expect(api.callsTo("PUT", `/purchases/${itemId}/category`)).toHaveLength(1))
    expect(screen.getByRole("dialog")).toBeInTheDocument()
  })
})
