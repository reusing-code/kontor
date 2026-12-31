import { hashKey, type QueryClient, type QueryKey } from "@tanstack/react-query"

// Refreshes every query but those below the key of something that was just
// deleted: a page or dialog may still show it, and refetching it would only
// answer 404.
export function invalidateAllExcept(qc: QueryClient, deleted: QueryKey) {
  const hash = hashKey(deleted)
  return qc.invalidateQueries({ predicate: ({ queryKey }) => hashKey(queryKey.slice(0, deleted.length)) !== hash })
}
