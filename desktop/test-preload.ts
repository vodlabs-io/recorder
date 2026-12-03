// bun test preload: unit tests never touch native windows, and Electrobun's SDK
// calls into its native libraries as soon as it is imported, which only exist
// inside a built app. Modules under test get inert stand-ins instead.

import { mock } from "bun:test";

class BrowserView {
	init() {}
}
class BrowserWindow {}

mock.module("electrobun/main", () => ({
	BrowserView,
	BrowserWindow,
	Screen: {},
	Session: {},
	Updater: {},
	Utils: {},
}));

// Tests read the host's English text, whatever the machine's OS language.
const { setLanguageChoice } = await import("./src/bun/i18n");
await setLanguageChoice("en");
