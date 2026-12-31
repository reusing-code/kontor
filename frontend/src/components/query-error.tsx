import { Link } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"
import { NotFoundPage } from "@/components/not-found-page"
import { Button } from "@/components/ui/button"
import { isNotFoundError } from "@/lib/api"

interface QueryErrorProps {
  error: Error
  onRetry: () => void
}

// What a page shows instead of its content when it could not be loaded; a 404
// is the not-found page.
export function QueryError({ error, onRetry }: QueryErrorProps) {
  const { t } = useTranslation()
  if (isNotFoundError(error)) return <NotFoundPage />

  return (
    <div className="space-y-4" role="alert">
      <h1 className="text-2xl font-bold">{t("errors.title")}</h1>
      <p className="text-muted-foreground">{error.message || t("common.error")}</p>
      <div className="flex flex-wrap gap-2">
        <Button type="button" onClick={onRetry}>{t("errors.retry")}</Button>
        <Button variant="outline" asChild>
          <Link to="/">{t("errors.home")}</Link>
        </Button>
      </div>
    </div>
  )
}
