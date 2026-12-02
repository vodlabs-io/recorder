// The languages the OS prefers, most preferred first, for the desktop host's
// own text. The host has no navigator; each OS keeps the list elsewhere.

// parseAppleLanguages reads `defaults read -g AppleLanguages`, a property list
// array: ("en-US", "pt-BR").
export function parseAppleLanguages(out: string): string[] {
  return [...out.matchAll(/"?([A-Za-z]{2,3}(?:[-_][A-Za-z0-9]+)*)"?\s*[,)\n]/g)]
    .map((m) => m[1].replace(/_/g, "-"))
    .filter((tag) => tag.length >= 2);
}

// posixLanguages reads the locale environment the way gettext does: LANGUAGE
// (a colon-separated list), then LC_ALL, LC_MESSAGES and LANG. "pt_BR.UTF-8"
// becomes "pt-BR"; C and POSIX name no language.
export function posixLanguages(env: Record<string, string | undefined>): string[] {
  const out: string[] = [];
  const add = (value: string | undefined) => {
    for (const part of (value ?? "").split(":")) {
      const tag = part.split(/[.@]/)[0].replace(/_/g, "-");
      if (tag && tag !== "C" && tag !== "POSIX" && !out.includes(tag)) out.push(tag);
    }
  };
  add(env.LANGUAGE);
  add(env.LC_ALL);
  add(env.LC_MESSAGES);
  add(env.LANG);
  return out;
}

function appleLanguages(): string[] {
  try {
    const res = Bun.spawnSync(["defaults", "read", "-g", "AppleLanguages"], { stderr: "ignore" });
    return res.success ? parseAppleLanguages(res.stdout.toString()) : [];
  } catch {
    return [];
  }
}

// hostLanguages lists the OS's preferred languages: macOS's language list,
// then the locale environment, then the runtime's default locale (which on
// Windows is the user's).
export function hostLanguages(): string[] {
  const out = [
    ...(process.platform === "darwin" ? appleLanguages() : []),
    ...posixLanguages(process.env),
  ];
  const fallback = Intl.DateTimeFormat().resolvedOptions().locale;
  if (fallback && !out.includes(fallback)) out.push(fallback);
  return out;
}
