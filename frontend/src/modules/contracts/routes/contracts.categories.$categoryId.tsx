import { createRoute } from "@tanstack/react-router"
import { rootRoute } from "@/routes/__root"
import { moduleGuard } from "@/modules/guard"
import { CategoryItemsPage } from "@/components/category-items/category-items-page"
import { contractItems } from "@/modules/contracts/config/category-items"
import { contractSortKeys } from "@/modules/contracts/config/contract-sort"
import { parseTableSearch } from "@/lib/table-sort"

export const contractsCategoryRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/contracts/categories/$categoryId",
  validateSearch: (search: Record<string, unknown>) => parseTableSearch(search, contractSortKeys),
  beforeLoad: moduleGuard("contracts"),
  component: ContractsCategoryDetailPage,
})

function ContractsCategoryDetailPage() {
  const { categoryId } = contractsCategoryRoute.useParams()
  const search = contractsCategoryRoute.useSearch()
  const navigate = contractsCategoryRoute.useNavigate()
  return (
    <CategoryItemsPage
      key={categoryId}
      config={contractItems}
      categoryId={categoryId}
      search={search}
      onSearchChange={(next) => void navigate({ search: next, replace: true, resetScroll: false })}
    />
  )
}
