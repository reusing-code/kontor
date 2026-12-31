import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { ApiError, setToken } from "@/lib/api"
import { updateSettings, changePassword, changeEmail, deleteModuleData, importModuleData, restoreBackup } from "@/lib/settings-repository"
import { useAuth } from "@/hooks/use-auth"
import { settingsQueryOptions } from "@/hooks/use-modules"
import { settingsKeys } from "@/lib/query-keys"
import i18n from "@/i18n"
import type { ModuleId } from "@/types/modules"
import type { SettingsUpdate } from "@/types/settings"

export function useSettings() {
  return useQuery(settingsQueryOptions)
}

export function useUpdateSettings() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (data: SettingsUpdate) => updateSettings(data),
    onSuccess: () => qc.invalidateQueries({ queryKey: settingsKeys.all }),
  })
}

export function useChangePassword() {
  return useMutation({
    mutationFn: ({ currentPassword, newPassword }: { currentPassword: string; newPassword: string }) =>
      changePassword(currentPassword, newPassword),
    onSuccess: ({ token }) => setToken(token),
  })
}

export function useChangeEmail() {
  const { updateUser } = useAuth()
  return useMutation({
    mutationFn: ({ currentPassword, newEmail }: { currentPassword: string; newEmail: string }) =>
      changeEmail(currentPassword, newEmail),
    onSuccess: (user) => updateUser(user),
  })
}

function dataErrorMessage(error: Error): string {
  const message = error.message || i18n.t("settings.restoreFailed")
  return error instanceof ApiError && error.code ? i18n.t(`settings.dataErrors.${error.code}`, { defaultValue: message }) : message
}

const dataErrorMeta = { errorMessage: dataErrorMessage }

// A restore or import changes settings and module data alike, so every query
// is refetched; also after a failure, which can leave a part.
export function useRestoreBackup() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (file: File) => restoreBackup(file),
    onSettled: () => qc.invalidateQueries(),
    meta: dataErrorMeta,
  })
}

export function useImportModule(id: ModuleId) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (file: File) => importModuleData(id, file),
    onSettled: () => qc.invalidateQueries(),
    meta: dataErrorMeta,
  })
}

// Links to the deleted entries are gone everywhere, and a failure leaves a
// part of the data deleted, so every query is refetched in any case.
export function useDeleteModuleData(id: ModuleId) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () => deleteModuleData(id),
    onSettled: () => qc.invalidateQueries(),
    meta: dataErrorMeta,
  })
}
