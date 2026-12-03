import { Updater } from "electrobun/main";
import { mkdirSync } from "fs";
import { join } from "path";
import { systemLanguage, type LanguageChoice } from "../../../shared/i18n/languages";

// The language picked in the app's Settings, kept next to the app's data so the
// tray and app menu use it from the start, before a window opens. The webview
// holds the same choice with its other preferences and sends it on every start.

async function filePath(): Promise<string> {
  const dir = await Updater.appDataFolder();
  mkdirSync(dir, { recursive: true });
  return join(dir, "language.json");
}

export async function loadLanguageChoice(): Promise<LanguageChoice> {
  try {
    const { choice } = (await Bun.file(await filePath()).json()) as { choice?: unknown };
    return typeof choice === "string" && choice ? choice : systemLanguage;
  } catch {
    return systemLanguage; // absent on first run
  }
}

export async function saveLanguageChoice(choice: LanguageChoice): Promise<void> {
  try {
    await Bun.write(await filePath(), JSON.stringify({ choice }));
  } catch (err) {
    console.error("saving the language choice failed:", err);
  }
}
