import { clsx, type ClassValue } from "clsx"
import { twMerge } from "tailwind-merge"

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs))
}

export function isValidDate(dateString: string): boolean {
  const dateObject = new Date(dateString)
  return !isNaN(dateObject.getTime())
}

// joinPath appends a file name to a session dir using the separator style the
// daemon's paths already use (the daemon may run on Windows).
export function joinPath(dir: string, name: string): string {
  const sep = dir.includes("\\") ? "\\" : "/"
  return dir.endsWith(sep) ? dir + name : dir + sep + name
}
