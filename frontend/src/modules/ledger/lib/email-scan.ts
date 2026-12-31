import type { TFunction } from "i18next"
import type { LedgerEmailScanStatus } from "@/modules/ledger/types"

const MAX_SHOWN_WARNINGS = 5

// The first warnings of a scan, and how many were left out.
export function shownScanWarnings(t: TFunction, warnings: string[]): string[] {
  const more = warnings.length - MAX_SHOWN_WARNINGS
  return more > 0
    ? [...warnings.slice(0, MAX_SHOWN_WARNINGS), t("ledger.email.scanWarningsMore", { count: more })]
    : warnings
}

// How an incomplete scan goes on.
export function incompleteScanText(t: TFunction, scan: Pick<LedgerEmailScanStatus, "more" | "resumes">): string {
  if (scan.more) return scan.resumes ? t("ledger.email.scanMoreResumes") : t("ledger.email.scanMore")
  return scan.resumes ? t("ledger.email.scanPartialResumes") : t("ledger.email.scanPartial")
}
