import { useRouter, type ErrorComponentProps } from "@tanstack/react-router"
import { QueryError } from "@/components/query-error"

// The router's default for an error thrown by a page or its guard.
export function RouteError({ error }: ErrorComponentProps) {
  const router = useRouter()
  return <QueryError error={error instanceof Error ? error : new Error(String(error))} onRetry={() => void router.invalidate()} />
}
