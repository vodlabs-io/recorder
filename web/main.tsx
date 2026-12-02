// Install the web DaemonClient. Must precede the App import: some modules
// resolve the client at module scope (quit-dialog, dashboard columns).
// (The desktop entry's disable-react-perf-track shim is a WKWebView-specific
// workaround and isn't needed in a real browser.)
import "./install-daemon-client";
import "@/i18n";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "@/index.css";
import App from "@/App";
import { reactErrorHandler } from "@/lib/error-reports";

createRoot(document.getElementById("root")!, {
	onUncaughtError: reactErrorHandler(),
	onCaughtError: reactErrorHandler(),
	onRecoverableError: reactErrorHandler(),
}).render(
	<StrictMode>
		<App />
	</StrictMode>,
);
