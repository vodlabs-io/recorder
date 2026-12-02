import { accessSync, constants } from "node:fs";
import { dirname } from "node:path";
import { i18n } from "./i18n";

// installFolder returns the folder the app was installed into: the parent of
// the bin folder holding the bundled bun (Contents/ on macOS).
export function installFolder(execPath: string): string {
  return dirname(dirname(execPath));
}

// installFolderWritable reports whether the app can replace its own files,
// which self-update needs. A system-wide package (the AUR package under /opt),
// a standard macOS account or a translocated app leaves it read-only.
export function installFolderWritable(execPath: string): boolean {
  try {
    accessSync(installFolder(execPath), constants.W_OK);
    return true;
  } catch {
    return false;
  }
}

export function readOnlyInstallMessage(): string {
  return i18n.t("desktop:update.readOnly");
}
