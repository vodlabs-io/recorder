// SignInWarning is shown before someone signs in to a platform that may stop
// showing the account anything once the recorder has used it.
export type SignInWarning = { title: string; body: string }

const warnings: Record<string, SignInWarning> = {
  bigo: {
    title: "Use a spare Bigo account",
    body:
      "Bigo's website can stop showing an account any rooms after it has looked " +
      "many up, and signing in again won't undo that. The recorder makes at most " +
      "24 lookups a day with your login, but that may not prevent it. Sign in " +
      "with a spare account, not the one you watch with.",
  },
}

// signInWarning returns the warning for platform, or null when it has none.
export function signInWarning(platform: string): SignInWarning | null {
  return warnings[platform] ?? null
}
