import { Link } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"
import { usePageTitle } from "@/hooks/use-page-title"
import { Button } from "@/components/ui/button"

// For an unknown URL and for the page of an entry that does not exist.
export function NotFoundPage() {
  const { t } = useTranslation()
  usePageTitle(t("errors.notFoundTitle"), t("app.title"))

  return (
    <div className="space-y-4">
      <h1 className="text-2xl font-bold">{t("errors.notFoundTitle")}</h1>
      <p className="text-muted-foreground">{t("errors.notFoundText")}</p>
      <Button variant="outline" asChild>
        <Link to="/">{t("errors.home")}</Link>
      </Button>
    </div>
  )
}
