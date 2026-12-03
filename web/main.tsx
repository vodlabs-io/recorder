// Install the web DaemonClient. Must precede the App import: some modules
// resolve the client at module scope (quit-dialog, dashboard columns).
// (The desktop entry's disable-react-perf-track shim is a WKWebView-specific
// workaround and isn't needed in a real browser.)
import "./install-daemon-client";
import { i18nReady } from "@/i18n";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "@/index.css";
import App from "@/App";
import { reactErrorHandler } from "@/lib/error-reports";

// The first render waits for the user's catalog, so it is never in English
// first; a catalog that fails to load leaves its text in English.
void i18nReady.finally(() =>
	createRoot(document.getElementById("root")!, {
		onUncaughtError: reactErrorHandler(),
		onCaughtError: reactErrorHandler(),
		onRecoverableError: reactErrorHandler(),
	}).render(
		<StrictMode>
			<App />
		</StrictMode>,
	),
);
