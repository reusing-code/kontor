import { useTranslation } from "react-i18next"
import { formatDateTime } from "@/lib/format"
import { incompleteScanText, shownScanWarnings } from "@/modules/ledger/lib/email-scan"
import type { LedgerEmailScanStatus } from "@/modules/ledger/types"

// The last finished scan of an account; the server keeps it across restarts.
export function LedgerEmailScanSummary({ scan }: { scan: LedgerEmailScanStatus }) {
  const { t } = useTranslation()
  if (scan.state === "idle" || scan.state === "running") {
    return null
  }
  const time = scan.finishedAt ? formatDateTime(scan.finishedAt) : ""
  const counts = [
    t("ledger.email.scanResult.counts", { scanned: scan.emailsScanned, created: scan.ordersNew }),
    ...(scan.draftsCreated ? [t("ledger.email.scanDrafts", { count: scan.draftsCreated })] : []),
    ...(scan.routedOut ? [t("ledger.email.scanRoutedOut", { count: scan.routedOut })] : []),
    ...(scan.skipped ? [t("ledger.email.scanResult.skipped", { count: scan.skipped })] : []),
  ]
  return (
    <div className="text-xs text-muted-foreground">
      <div>{t(`ledger.email.scanResult.${scan.state}`, { time, error: scan.error ?? "" })}</div>
      <div>{counts.join(" • ")}</div>
      {scan.state === "partial" ? <div>{incompleteScanText(t, scan)}</div> : null}
      {scan.warnings.length > 0 ? (
        <details>
          <summary>{t("ledger.email.scanWarnings", { count: scan.warnings.length })}</summary>
          <span className="whitespace-pre-line">{shownScanWarnings(t, scan.warnings).join("\n")}</span>
        </details>
      ) : null}
    </div>
  )
}
