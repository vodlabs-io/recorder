import { useState } from "react"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import { Label } from "@/components/ui/label"
import { Switch } from "@/components/ui/switch"
import type { GoogleSignInState } from "@shared/types"
import { getDaemonClient } from "@/lib/daemon"

// GoogleSignInCard is the Accounts page's switch for one Google sign-in shared
// by every platform's sign-in window. The page owns the state, because a
// sign-in window can change it (a Google sign-in made there is kept).
export function GoogleSignInCard({
  state,
  onChange,
}: {
  state: GoogleSignInState
  onChange: (state: GoogleSignInState) => void
}) {
  const client = getDaemonClient()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const run = async (fn: () => Promise<GoogleSignInState>) => {
    setBusy(true)
    setError(null)
    try {
      onChange(await fn())
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Card>
      <CardContent className="flex flex-col gap-2 p-4">
        <div className="flex items-start justify-between gap-4">
          <div className="space-y-1">
            <Label htmlFor="share-google-sign-in">Share one Google sign-in</Label>
            <p className="text-sm text-muted-foreground">
              Sign in to Google once in any sign-in window, and the next platform's
              "Continue with Google" won't ask for your Google password again. The
              Google sign-in stays in this app, on this device. YouTube keeps its own.
            </p>
          </div>
          <Switch
            id="share-google-sign-in"
            checked={state.shared}
            disabled={busy}
            onCheckedChange={(on) => void run(() => client.setGoogleSignInShared(on))}
          />
        </div>
        {state.shared && (
          <div className="flex items-center justify-between gap-4">
            <p className="text-sm text-muted-foreground">
              {state.held
                ? "Signed in to Google."
                : "Not signed in to Google yet. Continue with Google in any sign-in window, and that sign-in is kept."}
            </p>
            {state.held && (
              <Button
                size="sm"
                variant="outline"
                disabled={busy}
                onClick={() => void run(() => client.forgetGoogleSignIn())}
              >
                Sign out of Google
              </Button>
            )}
          </div>
        )}
        {error && <p className="text-xs text-destructive">{error}</p>}
      </CardContent>
    </Card>
  )
}
