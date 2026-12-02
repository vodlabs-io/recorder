import * as React from "react"
import { Loader2 } from "lucide-react"
import { useTranslation } from "react-i18next"
import { Button } from "@/components/ui/button"
import {
  AlertDialog,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { getDaemonClient, type QuitPrompt } from "@/lib/daemon"
import { i18n } from "@/i18n"
import { formatList } from "@/i18n/format"

const client = getDaemonClient()

// Phase drives the dialog: "idle" hidden, "prompt" asks before quitting while
// work is in flight, "finishing" shows progress after the user confirms (the
// app exits on its own once the daemon has drained and closed).
type Phase = "idle" | "prompt" | "finishing"

// describePending summarizes what stopping the daemon will interrupt or finish,
// e.g. "2 recordings in progress and 1 still saving". Shared with the Update
// tab, which warns off the same counts before an install restarts the daemon.
export function describePending({ recording, processing }: QuitPrompt): string {
  const parts: string[] = []
  if (recording > 0) parts.push(i18n.t("dialogs:quit.inProgress", { count: recording }))
  if (processing > 0) parts.push(i18n.t("dialogs:quit.saving", { count: processing }))
  return formatList(parts)
}

/**
 * QuitDialog handles the graceful-quit UX. The bun process asks to quit (via the
 * onQuitRequested push, or the getQuitPrompt pull when the window was just
 * reopened from the tray) only when the daemon has recordings/processing in
 * flight; the user can wait for it to finish or quit now. It's mounted once at
 * the app root.
 */
export function QuitDialog() {
  const { t } = useTranslation("dialogs", { keyPrefix: "quit" })
  const [{ phase, pending }, setState] = React.useState<{
    phase: Phase
    pending: QuitPrompt | null
  }>({ phase: "idle", pending: null })

  React.useEffect(() => {
    // Only open from idle: once the user has confirmed (finishing), a late push
    // shouldn't bounce the dialog back to the prompt.
    const open = (prompt: QuitPrompt) =>
      setState((s) => (s.phase === "idle" ? { phase: "prompt", pending: prompt } : s))

    const unsubscribe = client.onQuitRequested(open)
    // Catch a prompt that fired before this just-reopened window mounted.
    client
      .getQuitPrompt()
      .then((prompt) => {
        if (prompt) open(prompt)
      })
      .catch(() => {})
    return unsubscribe
  }, [])

  function handleCancel() {
    setState({ phase: "idle", pending: null })
    client.cancelQuit().catch(() => {})
  }

  function handleConfirm() {
    setState((s) => ({ ...s, phase: "finishing" }))
    client.confirmQuit().catch(() => {})
  }

  function handleForce() {
    client.forceQuit().catch(() => {})
  }

  return (
    <AlertDialog
      open={phase !== "idle"}
      onOpenChange={(open) => {
        // Map Escape to Cancel, but only while prompting — once we're finishing,
        // shutdown is already underway and there's nothing to cancel.
        if (!open && phase === "prompt") handleCancel()
      }}
    >
      <AlertDialogContent>
        {phase === "finishing" ? (
          <>
            <AlertDialogHeader>
              <AlertDialogTitle>{t("finishingTitle")}</AlertDialogTitle>
              <AlertDialogDescription>{t("finishingText")}</AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <div className="mr-auto flex items-center text-muted-foreground text-sm">
                <Loader2 className="mr-2 h-4 w-4 animate-spin" />
                {t("working")}
              </div>
              <Button variant="destructive" onClick={handleForce}>
                {t("quitNow")}
              </Button>
            </AlertDialogFooter>
          </>
        ) : (
          <>
            <AlertDialogHeader>
              <AlertDialogTitle>{t("title")}</AlertDialogTitle>
              <AlertDialogDescription>
                {pending
                  ? t("descriptionPending", { pending: describePending(pending) })
                  : t("description")}
              </AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <Button variant="outline" onClick={handleCancel}>
                {t("cancel")}
              </Button>
              <Button onClick={handleConfirm}>{t("quit")}</Button>
            </AlertDialogFooter>
          </>
        )}
      </AlertDialogContent>
    </AlertDialog>
  )
}

export default QuitDialog
