// Declare the app's languages in the macOS bundle's Info.plist, so macOS knows
// which languages the app speaks (System Settings › Language & Region ›
// Applications lists the app with them) and its own dialogs follow the app's
// language. The app's text is in its catalogs, not in .lproj folders, which is
// what CFBundleLocalizations is for.
//
// Runs from the postBuild hook (scripts/post-build.ts), before Hutch signs the
// bundle: editing Info.plist after signing would break the signature.

import { existsSync, readdirSync } from "node:fs";
import { join } from "node:path";
import { sourceLanguage, supportedLanguages } from "../shared/i18n/languages";

if (process.env.ELECTROBUN_OS !== "macos") process.exit(0);

const fail = (msg: string): never => {
	throw new Error(`mac-localizations: ${msg}`);
};

const buildDir = process.env.ELECTROBUN_BUILD_DIR ?? fail("ELECTROBUN_BUILD_DIR is unset");
const plists = readdirSync(buildDir)
	.filter((name) => name.endsWith(".app"))
	.map((name) => join(buildDir, name, "Contents", "Info.plist"))
	.filter((path) => existsSync(path));
if (plists.length !== 1) fail(`expected one .app with Contents/Info.plist in ${buildDir}, found ${plists.length}`);

const plutil = (...args: string[]) => {
	const { exitCode, stderr } = Bun.spawnSync(["plutil", ...args, plists[0]!], { stderr: "pipe" });
	if (exitCode !== 0) fail(`plutil ${args[0]} ${args[1]}: ${stderr.toString().trim()}`);
};
plutil("-replace", "CFBundleDevelopmentRegion", "-string", sourceLanguage);
plutil("-replace", "CFBundleLocalizations", "-json", JSON.stringify(supportedLanguages));
console.log(`mac-localizations: ${supportedLanguages.join(", ")} in ${plists[0]}`);
