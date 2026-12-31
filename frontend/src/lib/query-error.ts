import type { UseQueryResult } from "@tanstack/react-query"
import { isNotFoundError } from "@/lib/api"

// pageError is the error a page has to show instead of its content: a 404
// always, any other error only while there is no data. A failed refetch in the
// background keeps the loaded page, and with it what the user is typing there.
export function pageError({ error, data }: Pick<UseQueryResult, "error" | "data">): Error | null {
  return error && (data === undefined || isNotFoundError(error)) ? error : null
}
