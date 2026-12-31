import { QueryClientProvider } from "@tanstack/react-query"
import { createMemoryHistory, RouterProvider } from "@tanstack/react-router"
import { render } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { Toaster } from "sonner"
import { AuthProvider } from "@/hooks/use-auth"
import { setToken } from "@/lib/api"
import { queryClient } from "@/lib/query-client"
import { createAppRouter } from "@/routes/router"

// The endpoints the layout around every page reads, with all modules enabled.
export const layoutRoutes = {
  "GET /settings": { renewalDays: 30, reminderFrequency: "weekly", enabledModules: ["contracts", "purchases", "auto", "ledger"] },
  "GET /capabilities": { llm: false, llmVision: false, bankImport: false },
  "GET /drafts/summary": { total: 0, pending: 0 },
  "GET /paperless/config": { configured: false },
  "GET /modules/contracts/categories": [],
  "GET /modules/purchases/categories": [],
  "GET /vehicles": [],
  "GET /ledger/accounts": [],
}

// renderRoute shows the whole app at path for a signed-in user, on a memory
// history. The route guards read the app's query client, so it is used here
// too, emptied and without retries.
export async function renderRoute(path: string) {
  queryClient.clear()
  queryClient.setDefaultOptions({ queries: { retry: false }, mutations: { retry: false } })
  setToken("test-token")
  const router = createAppRouter(createMemoryHistory({ initialEntries: [path] }))
  await router.load()
  const user = userEvent.setup()
  const result = render(
    <QueryClientProvider client={queryClient}>
      <AuthProvider>
        <RouterProvider router={router as never} />
        <Toaster />
      </AuthProvider>
    </QueryClientProvider>,
  )
  return { ...result, user, router, queryClient }
}
