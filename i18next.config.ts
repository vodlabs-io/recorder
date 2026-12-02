import { defineConfig } from "i18next-cli";

// Message catalogs. English is written by hand in shared/i18n/locales/en; other
// languages are translations of it. `bun run i18n:check` fails when the code
// uses a key the English catalog lacks, the catalog keeps a key nothing uses,
// or the generated types are out of date.
export default defineConfig({
	locales: ["en"],
	extract: {
		input: ["ui/mainview/**/*.{ts,tsx}", "web/**/*.{ts,tsx}", "shared/**/*.ts"],
		ignore: ["**/*.test.ts", "**/dist/**"],
		output: "shared/i18n/locales/{{language}}/{{namespace}}.json",
		defaultNS: "common",
		primaryLanguage: "en",
		sort: false,
		indentation: "\t",
	},
	types: {
		input: ["shared/i18n/locales/en/*.json"],
		output: "ui/mainview/i18n/i18next.d.ts",
		resourcesFile: "ui/mainview/i18n/resources.d.ts",
	},
});
