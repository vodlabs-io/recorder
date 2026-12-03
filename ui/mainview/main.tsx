// Must precede the react-dom import: disables React's dev performance track,
// which leaks memory in the Electrobun WKWebView. See the module for details.
import "./lib/disable-react-perf-track";
// Install the Electrobun DaemonClient. Must precede the App import: some
// modules resolve the client at module scope (quit-dialog, dashboard columns).
import "./lib/daemon/electrobun-client";
import { i18nReady } from "./i18n";
import { syncHostLanguage } from "./lib/language";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "./index.css";
import App from "./App";
import { reactErrorHandler } from "./lib/error-reports";

// The first render waits for the user's catalog and the host's language list,
// so it is never in another language first; a catalog that fails to load leaves
// its text in English.
void Promise.all([i18nReady, syncHostLanguage(500)]).finally(() =>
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
