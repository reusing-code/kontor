import { useState } from "react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"
import { useAuth } from "@/hooks/use-auth"
import { useChangeEmail } from "@/hooks/use-settings"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Button } from "@/components/ui/button"

export function EmailSettingsCard() {
  const { t } = useTranslation()
  const { user } = useAuth()
  const changeEmail = useChangeEmail()
  const [newEmail, setNewEmail] = useState("")
  const [currentPassword, setCurrentPassword] = useState("")

  function handleSubmit(e: React.FormEvent) {
    e.preventDefault()
    changeEmail.mutate(
      { currentPassword, newEmail },
      {
        onSuccess: () => {
          toast.success(t("settings.emailChanged"))
          setNewEmail("")
          setCurrentPassword("")
        },
      },
    )
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle>{t("settings.changeEmail")}</CardTitle>
        <CardDescription>
          {user ? t("settings.changeEmailDescription", { email: user.email }) : t("settings.changeEmailDescriptionNoUser")}
        </CardDescription>
      </CardHeader>
      <CardContent>
        <form onSubmit={handleSubmit} className="space-y-4 max-w-sm">
          <div className="space-y-2">
            <Label htmlFor="newEmail">{t("settings.newEmail")}</Label>
            <Input
              id="newEmail"
              type="email"
              autoComplete="email"
              value={newEmail}
              onChange={(e) => setNewEmail(e.target.value)}
              required
            />
          </div>
          <div className="space-y-2">
            <Label htmlFor="emailCurrentPassword">{t("settings.currentPassword")}</Label>
            <Input
              id="emailCurrentPassword"
              type="password"
              autoComplete="current-password"
              value={currentPassword}
              onChange={(e) => setCurrentPassword(e.target.value)}
              required
            />
          </div>
          <Button type="submit" disabled={changeEmail.isPending}>
            {t("settings.changeEmail")}
          </Button>
        </form>
      </CardContent>
    </Card>
  )
}
