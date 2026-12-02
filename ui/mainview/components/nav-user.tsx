import { useTranslation } from "react-i18next"
import { defaultVariables } from "@shared/i18n/languages"
import { useState } from "react"
import { ChevronsUpDown, ExternalLink, LogIn, LogOut, Share2, User } from "lucide-react"

import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { Avatar, AvatarFallback } from "@/components/ui/avatar"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  useSidebar,
} from "@/components/ui/sidebar"
import { getDaemonClient } from "@/lib/daemon"
import { useCloudAccount, useSharingVisible } from "@/state/sharing"

// The account page, where a signed-in Recorder can also be unlinked.
const DASHBOARD_URL = "https://dashboard.vodlabs.io"

// errorText turns a failed call into a line for the menu.
function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

// NavUser is the VodLabs account area at the bottom of the sidebar. Signed
// out, a Sign in button opens the confirmation page in the browser; the
// daemon watches for the confirmation, and the account arrives through the
// daemon.cloud_account key. Signed in, it shows the account with a menu.
//
// Signing in only lets this Recorder share VODs: nothing reaches it from the
// account. While Sharing is a closed test, a Recorder that isn't signed in
// shows nothing here (see SHARING_OPEN).
export function NavUser() {
  const { t } = useTranslation("sharing")
  const { isMobile } = useSidebar()
  const account = useCloudAccount()
  const visible = useSharingVisible()
  const [busy, setBusy] = useState(false)
  const [waiting, setWaiting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [confirmSignOut, setConfirmSignOut] = useState(false)

  if (!visible) return null

  const signIn = async () => {
    setBusy(true)
    setError(null)
    try {
      const client = getDaemonClient()
      const start = await client.startCloudSignIn()
      // The daemon keeps watching for the confirmation, so a closed browser
      // tab costs nothing: pressing Sign in again starts over.
      await client.openExternal(start.url)
      setWaiting(true)
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }

  const signOut = async () => {
    setBusy(true)
    setError(null)
    try {
      await getDaemonClient().cloudSignOut()
      setWaiting(false)
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
      setConfirmSignOut(false)
    }
  }

  if (!account?.linked) {
    return (
      <SidebarMenu>
        <SidebarMenuItem>
          <div className="flex flex-col gap-1 p-1 group-data-[collapsible=icon]:p-0">
            <Button
              variant="outline"
              size="sm"
              className="w-full justify-start gap-2 group-data-[collapsible=icon]:justify-center"
              disabled={busy}
              onClick={signIn}
            >
              <LogIn className="size-4" />
              <span className="group-data-[collapsible=icon]:hidden">
                {busy ? t("signIn.opening") : t("signIn.button")}
              </span>
            </Button>
            {waiting && !error && (
              <span className="px-1 text-xs text-muted-foreground group-data-[collapsible=icon]:hidden">
                {t("signIn.confirm")}
              </span>
            )}
            {error && (
              <span className="px-1 text-xs text-destructive group-data-[collapsible=icon]:hidden">
                {error}
              </span>
            )}
          </div>
        </SidebarMenuItem>
      </SidebarMenu>
    )
  }

  const email = account.email || t("account.signedIn")
  const initial = email.charAt(0).toUpperCase()

  return (
    <SidebarMenu>
      <SidebarMenuItem>
        <DropdownMenu>
          <DropdownMenuTrigger
            render={
              <SidebarMenuButton
                size="lg"
                className="data-popup-open:bg-sidebar-accent data-popup-open:text-sidebar-accent-foreground"
              >
                <Avatar className="h-8 w-8 rounded-lg">
                  <AvatarFallback className="rounded-lg">{initial}</AvatarFallback>
                </Avatar>
                <div className="grid flex-1 text-left text-sm leading-tight">
                  <span className="truncate font-medium">{defaultVariables.brand}</span>
                  <span className="truncate text-xs">{email}</span>
                </div>
                <ChevronsUpDown className="ml-auto size-4" />
              </SidebarMenuButton>
            }
          />
          <DropdownMenuContent
            className="w-(--anchor-width) min-w-56 rounded-lg"
            side={isMobile ? "bottom" : "right"}
            align="end"
            sideOffset={4}
          >
            <DropdownMenuGroup>
              <DropdownMenuLabel className="p-0 font-normal">
                <div className="flex items-center gap-2 px-1 py-1.5 text-left text-sm">
                  <User className="size-4" />
                  <span className="truncate text-xs">{email}</span>
                </div>
              </DropdownMenuLabel>
            </DropdownMenuGroup>
            <DropdownMenuSeparator />
            <DropdownMenuItem
              onClick={() => {
                window.location.hash = "#/settings/sharing"
              }}
            >
              <Share2 />
              {t("account.menu")}
            </DropdownMenuItem>
            <DropdownMenuItem onClick={() => getDaemonClient().openExternal(DASHBOARD_URL)}>
              <ExternalLink />
              {t("account.yourAccount")}
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem disabled={busy} onClick={() => setConfirmSignOut(true)}>
              <LogOut />
              {t("account.signOut")}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
        {error && <span className="px-2 text-xs text-destructive">{error}</span>}
        <AlertDialog open={confirmSignOut} onOpenChange={(o) => !o && !busy && setConfirmSignOut(false)}>
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>{t("account.signOutTitle", { email })}</AlertDialogTitle>
              <AlertDialogDescription>{t("account.signOutText")}</AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <AlertDialogCancel disabled={busy}>{t("account.cancel")}</AlertDialogCancel>
              <AlertDialogAction
                disabled={busy}
                onClick={(e) => {
                  e.preventDefault()
                  void signOut()
                }}
              >
                {t("account.signOut")}
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      </SidebarMenuItem>
    </SidebarMenu>
  )
}
