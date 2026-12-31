import { createRoute } from "@tanstack/react-router"
import { rootRoute } from "@/routes/__root"
import { moduleGuard } from "@/modules/guard"
import { CategoryItemsPage } from "@/components/category-items/category-items-page"
import { purchaseItems } from "@/modules/purchases/config/category-items"
import { purchaseSortKeys } from "@/modules/purchases/config/purchase-sort"
import { parseTableSearch } from "@/lib/table-sort"

export const purchasesCategoryRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/purchases/categories/$categoryId",
  validateSearch: (search: Record<string, unknown>) => parseTableSearch(search, purchaseSortKeys),
  beforeLoad: moduleGuard("purchases"),
  component: PurchasesCategoryDetailPage,
})

function PurchasesCategoryDetailPage() {
  const { categoryId } = purchasesCategoryRoute.useParams()
  const search = purchasesCategoryRoute.useSearch()
  const navigate = purchasesCategoryRoute.useNavigate()
  return (
    <CategoryItemsPage
      key={categoryId}
      config={purchaseItems}
      categoryId={categoryId}
      search={search}
      onSearchChange={(next) => void navigate({ search: next, replace: true, resetScroll: false })}
    />
  )
}
