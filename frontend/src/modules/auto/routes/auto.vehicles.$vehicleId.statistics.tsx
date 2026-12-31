import { getRouteApi, Link } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"
import { ArrowLeft } from "lucide-react"
import { usePageTitle } from "@/hooks/use-page-title"
import { pageError } from "@/lib/query-error"
import { QueryError } from "@/components/query-error"
import { useVehicle, useVehicleSummary } from "@/modules/auto/hooks/use-vehicles"
import { Button } from "@/components/ui/button"
import { VehicleDashboard } from "@/modules/auto/components/vehicle-dashboard"
import { VehicleStatistics } from "@/modules/auto/components/vehicle-statistics"

const routeApi = getRouteApi("/auto/vehicles/$vehicleId/statistics")

export function AutoVehicleStatisticsPage() {
  const { t } = useTranslation()
  const { vehicleId } = routeApi.useParams()
  const vehicleQuery = useVehicle(vehicleId)
  const { data: vehicle } = vehicleQuery
  const summaryQuery = useVehicleSummary(vehicleId)
  const { data: summary } = summaryQuery

  usePageTitle(
    vehicle ? `${vehicle.name} – ${t("vehicleSummary.statistics")}` : t("vehicleSummary.statistics"),
    t("app.title"),
  )

  const error = pageError(vehicleQuery) ?? pageError(summaryQuery)
  if (error) {
    return <QueryError error={error} onRetry={() => void Promise.all([vehicleQuery.refetch(), summaryQuery.refetch()])} />
  }

  return (
    <div className="space-y-6">
      <div className="flex items-center gap-4">
        <Button variant="ghost" size="icon" asChild>
          <Link to="/auto/vehicles/$vehicleId" params={{ vehicleId }} aria-label={t("vehicleSummary.backToVehicle")} title={t("vehicleSummary.backToVehicle")}>
            <ArrowLeft className="h-4 w-4" />
          </Link>
        </Button>
        <h1 className="text-2xl font-bold">
          {vehicle?.name ?? "..."} – {t("vehicleSummary.statistics")}
        </h1>
      </div>

      {summary && (
        <>
          <VehicleDashboard summary={summary} />
          <VehicleStatistics summary={summary} />
        </>
      )}
    </div>
  )
}
