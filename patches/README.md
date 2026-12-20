# Patches

Source patches we carry against third-party code, with the built artefacts they
produce. Each one exists because a bug upstream blocks a feature here and the
fix has not landed (or shipped) yet.

## `electrobun-2.0.7-sdk.patch`

Against Electrobun's TypeScript SDK as Hutch projects it into `.hutch/devkit`,
which the main process is bundled from. The npm package carries no SDK, so
there is nothing for `bun install` to patch: Electrobun's `preBuild` hook
(`scripts/patch-electrobun-sdk.ts`) applies it with `git apply` after Hutch has
prepared the devkit, skips it when the devkit is already patched, and fails the
build when it neither applies nor is applied. Hutch leaves edits to the devkit
in place between builds and re-projects it only when the Electrobun version
changes, so a version bump without a matching `electrobun-<version>-sdk.patch`
fails the build until the patch is re-cut.

### Why Bun 1.4

Bun 1.3.x corrupts JavaScriptCore's strong-handle list whenever native code
calls a `threadsafe` JSCallback: `FFI_Callback_threadsafe_call` copies the
callback's wrapper, and with it two `JSC::Strong` handles, on the calling thread
with no lock (oven-sh/bun `src/jsc/bindings/JSFFIFunction.cpp`; fixed in
88403d981, first released in 1.4.0). Electrobun delivers every window and
webview event that way from the UI thread, so the app died after hours of use:
in the GC marker (`HandleSet::visitStrongHandles`), in the Worker, or with the
collector spinning at full CPU.

A standalone reproduction (a pthread calling a threadsafe JSCallback, no
Electrobun) crashed 10 of 10 runs within a second on 1.3.14, and survived 10 of
10 on 1.4.2 plus ten minutes under `BUN_JSC_collectContinuously=1`.

Electrobun 2.0.7 bundles Bun 1.4.4 for `build.mainProcess: "bun"` apps, which
has the fix, and reads 1.4's string-typed `cstring` callback arguments itself.

### What the patch changes

1. **Exceptions in threadsafe callbacks.** On Bun 1.4 an exception escaping a
   threadsafe JSCallback kills the Worker (with nothing logged) or segfaults;
   one throw was enough to reproduce it. App listeners (`win.on`, `view.on`,
   tray, menus) run inside these callbacks and Node's `EventEmitter` does not
   catch, so a bug in any listener would take down the whole app.
   `emitEvent` logs a listener's throw instead.

2. **Page events must be ones a page sends.** A page's preload reports events
   (dom-ready, host-message, ...) over the event bridge as JSON. Electrobun
   2.x already drops one that names another webview than its sender, but any
   page could still raise events only native code sends (`will-navigate`,
   `download-started`) on its own webview. The stream sniffer loads arbitrary
   pages and deletes the file a `download-started` event names, so a page could
   have it delete files in `~/Downloads`. `parseWebviewEventBridgeMessage` now
   also drops an event whose name is not one a preload emits.

### Players in iframes

The stream sniffer (`desktop/src/bun/stream-sniff.ts`) has to see embedded
players, which are usually another site's iframe. On macOS and Linux,
Electrobun installs custom preloads and the native bridge in the main frame
only, so the sniffer cannot run inside an iframe there. When a page shows no
live stream after a few seconds, the sniffer opens the iframe most likely to
hold its player as the page instead (`pickFrame` in `stream-sniff-rank.ts`).
Windows already runs a custom preload in every frame.

## `electrobun-2.0.7-sdk-menu-data.patch`

Same SDK and same hook, in its own file because the hook leaves a patch already
in the devkit alone, and re-cutting the one above would fail every devkit that
has its old form. `serializeMenuAction` stores an entry per menu item, data or
not, and frees it only when that item is clicked, so every rebuild leaked one
entry per item. The tray menu rebuilds every few seconds while recording.

## `electrobun-2.0.7-sdk-native-strings.patch`

Same SDK and same hook, its own file for the same reason as the menu-data
patch. The SDK half of `electrobun-2.0.7-macos-native-strings.patch`,
`electrobun-2.0.7-win-native-strings.patch` and
`electrobun-2.0.7-linux-native-strings.patch` (below): it releases the strings
each patched wrapper hands over.

- `Session.cookies.get()` and `Screen.getAllDisplays()` /
  `getPrimaryDisplay()` declare their results as pointers there, and
  `takeNativeString` reads each one and frees it with the wrapper's
  `freeNativeString`. Each `cookies.get()` leaked a copy of the partition's
  whole jar, and every login capture and refresh reads one.
- `ownedWebviewEventJSCallback`, registered with
  `setOwnedWebviewEventHandler`, receives the wrapper's own webview events as
  pointers and frees them once read. Events that core relays keep arriving
  through `webviewEventJSCallback`, which must not free them: core frees its
  own copy.

Each platform's wrapper has both exports, and the SDK declares them in that
platform's block (`bun:ffi` rejects a whole library over one missing symbol).

Enabling a platform re-cuts this patch, because it changes lines the patch
itself adds: a second patch on top would make this one look neither applied nor
applicable. A devkit that holds an older form then fails the build with "does
not apply; re-cut it". Delete `.hutch/devkit` and build again.

## `electrobun-2.0.7-win-cookie-api.patch`

Against `blackboardsh/electrobun` at tag `v2.0.7`, file
`package/src/native/win/nativeWrapper.cpp`. Makes the `Session` cookie API work
on Windows.

`Session.fromPartition(p).cookies.get()` returned `[]` and `.set()` returned
`false` for every partition, while the cookies were plainly present in the
profile on disk. That is the whole mechanism behind desktop platform login: the
sign-in window can render perfectly and still never complete, because
`captureCookies()` never sees a session cookie. It also breaks `wipePartition()`
and the browser-context signed-fetch relay, which round-trips its result through
cookies. Reproduced on 1.18.1 and on 2.0.1; 2.0.2's session exports differ from
1.18.1's only in their UTF-8 conversion, so an upgrade does not fix it.

Three defects, all in the five `session*` exports:

1. **Wrong thread.** Every `ICoreWebView2` interface is apartment-threaded and
   belongs to the thread running the message loop in `startEventLoop`. These
   exports are called over FFI from the app's bun Worker — a different thread —
   so they were making cross-apartment calls on raw pointers, and the completion
   handlers they scheduled were delivered to a queue the caller was not
   draining. Every other webview API in that file already hops across with
   `MainThreadDispatcher`. Fixed by routing through `onUIThread` and waiting with
   `CoWaitForMultipleHandles` so the UI thread keeps dispatching while it blocks.

2. **Wrong partition.** Each partition is its own WebView2 environment with its
   own jar, and the lookups took "whichever view is first in the map" — so at
   best another partition's cookies, at worst a view with none. Views now record
   the partition they were created with, and the lookups match on it.

3. **Registry keyed per window.** `g_webview2Views` was keyed by the container
   HWND, which every view in a window shares, so a second view evicted the
   first. Now keyed by webview id. (2.0.2 already erases a view's entry in
   `remove()`, which 1.18.1 never did.)

The patch also JSON-escapes cookie values on the way out (they were interpolated
raw, so one quote or backslash produced JSON the JS side silently read as `[]`).

## Same-origin policy in named partitions

Carried in the same patch file, because it is the same file and the same build.

Electrobun passed `--disable-web-security` to every WebView2 environment on
Windows. Unlike current Chrome, which now ignores the flag, WebView2 honours it:
verified by a cross-origin `fetch` to a no-CORS origin returning 200 inside a
login webview. So every third-party page we host — a platform's own login page,
with the user's session cookies — ran with the same-origin policy switched off,
free to read any origin it liked.

The flag is now given only to the default partition, where the app's own trusted
pages live and where the `views://` scheme and file dialogs were set up against
that behaviour. The condition is the partition rather than the view's `sandbox`
flag on purpose: WebView2 keys an environment by its user data folder, which
comes from the partition, and a second environment for the same folder with
different options fails outright — only a per-partition decision stays
consistent.

Verified after the rebuild: a named partition reports `SOP ENFORCED`, the default
partition is unchanged.

This was investigated as a suspect for TikTok's QR login failing on Windows. It
is not the cause — a fresh Chrome profile on the same machine got the same
`error_code: 7` "Maximum number of attempts reached" from
`passport/web/check_qrconnect`, so that limit is scoped to the IP or device, not
the browser. Worth fixing on its own terms regardless.

Verified on this machine after the rebuild: 7 cookies read back from the right
partition with HttpOnly values intact (`ttwid`, `tt_csrf_token`), an unrelated
partition reading 0, and set/remove round-tripping. Reads settle at 3-9ms once the
page is up. A read issued while the webview is still initialising waits out the 5s
timeout and returns empty — the wait pumps messages so the UI stays responsive, and
the login path only reads on navigation events, so it does not hit this.

## The event bridge in sandboxed views

Carried in the same patch file.

Touching `chrome.webview.hostObjects` at all breaks some sites. TikTok's QR
login is one: the page starts rejecting its own polling endpoint
(`check_qrconnect` answering `error_code: 7`) the moment the page's JS
environment has been through that proxy, which made desktop sign-in impossible
on Windows however long you waited. Electrobun's preload reached for it on every
page, to find the event bridge:

    window.__electrobunEventBridge = ... || window.chrome?.webview?.hostObjects?.eventBridge;

Established by bisection against a bare WebView2 host (a window, a WebView2, a
URL, no Electrobun), which polls 16/16 successfully. Adding Electrobun's browser
arguments, its `views://` scheme registration, or its host objects changes
nothing; adding its preload takes it to 0/17. Within the preload it is none of
the four init calls -- it is the bridge lookup they share. Reading the bare
container property is enough, and it fails whether or not the host object is
actually registered. A trivial injected script and plain globals are both fine.

Sandboxed views now reach the bridge through `chrome.webview.postMessage`,
which is safe even when called. The shim is registered as a document-created
script BEFORE the preload, so the preload's "||" chain short-circuits on
`window.__electrobunEventBridge` and never evaluates the hostObjects fallback;
a new `add_WebMessageReceived` handler routes those messages to the same
callback the host object fed. Trusted views are untouched -- they carry our own
pages and need the RPC bridges.

A lazy getter instead of a shim does not work: fingerprinting code enumerates
`window`, which fires the getter (0/16).

Verified end to end: the app's login webview went from 2 successes then 14
errors to 16/16 -- cleaner than a fresh Edge sampled at the same moment (9/3) --
`dom-ready` still arrives over the new transport (browser-context depends on
it), and a real QR sign-in completed with the account showing Active.

### The built artefact

Built with this patch, `electrobun-2.0.7-win-native-strings.patch` and
`electrobun-2.0.7-win-proxy.patch` (below).

`desktop/native/win-x64/libNativeWrapper.dll` and
`desktop/native/win-arm64/libNativeWrapper.dll` are the patched builds, committed
deliberately (`.gitignore` has exceptions for them) because a Windows build
without one ships a sign-in flow that cannot finish, and an SDK that cannot
load its wrapper.
`scripts/vendor-native.ts` copies the one for the build's architecture over the stock
library in the assembled bundle during Electrobun's `postBuild` hook, and fails
the build rather than falling back. `ELECTROBUN_VERSION` beside each names the
release it was built from; the native ABI changes between releases, so the hook also fails
when that is not the release being built.

The committed copies are `v2.0.7` builds, from
`ecf2f0ca8d273c49f51907b26d86178669a0ecec`, built by workflow run 50224510694:

- x64: SHA-256 `bea62c84820012a4b6ed6c57a849ff065ed7324f06a406ed9caadcd42a928f77`.
- arm64: SHA-256 `4e59e2325f7cf4ce9950f8f667b0ef652b10bc9b42c42cbbd812a27eb2280601`.

### Rebuilding

`.github/workflows/electrobun-native-win.yml` checks out the pinned electrobun
tag, applies `electrobun-<version>-win-cookie-api.patch`,
`electrobun-<version>-win-native-strings.patch` and
`electrobun-<version>-win-proxy.patch`, in that order, and builds with Hutch
the way upstream's release workflow does, natively on an x64 and an ARM64
runner. It runs by hand from the Actions tab, and by itself on a pull request
that changes a Windows patch. Commit each artifact to
`desktop/native/win-<arch>/`. It sets `timeout-minutes`
because a run once stalled for 2+ hours at the CEF extraction step, which
normally takes ~15s.

**Building locally**, e.g. on a spare Windows machine, is a faster iteration
loop than a CI round trip. Needs Visual Studio 2022 Build Tools (`winget install
Microsoft.VisualStudio.2022.BuildTools --override "--add
Microsoft.VisualStudio.Workload.VCTools --includeRecommended"`), CMake
(`winget install Kitware.CMake`), Node.js (`winget install OpenJS.NodeJS.LTS`)
and Hutch (`irm https://hutch.blackboard.sh/hutch/install.ps1 | iex`).

    git clone --branch v2.0.7 --recurse-submodules ^
        https://github.com/blackboardsh/electrobun.git electrobun
    cd electrobun
    git apply ..\recorder\patches\electrobun-2.0.7-win-cookie-api.patch
    git apply ..\recorder\patches\electrobun-2.0.7-win-native-strings.patch
    git apply ..\recorder\patches\electrobun-2.0.7-win-proxy.patch
    cd package
    hutch run install
    call "C:\Program Files (x86)\Microsoft Visual Studio\2022\BuildTools\VC\Auxiliary\Build\vcvarsall.bat" x64
    rem on Windows on Arm: vcvarsall.bat arm64, and set ELECTROBUN_BUILD_ARCH=arm64
    hutch build.ts --release --core-only

Run it from a plain command prompt: with Git Bash's `tar` ahead of Windows' own
on `PATH`, unpacking the vendored archives fails.

`dist\libNativeWrapper.dll` is the result. A local build embeds that
machine's own paths in its debug info (unavoidable with MSVC unless the PDB
path is scrubbed) — harmless, but worth naming the machine and recording the
checksum here so the artefact's origin stays traceable either way.

When bumping electrobun, re-cut the patches against the new tag, rebuild, and
update the checksum, commit hash and `ELECTROBUN_VERSION`.

## `electrobun-2.0.7-win-native-strings.patch`

Against the same file as `electrobun-2.0.7-win-cookie-api.patch`, and cut on top
of it: apply that one first. Stops the Windows wrapper leaking the strings it
hands to the SDK (issue 227), the way
`electrobun-2.0.7-macos-native-strings.patch` (below) does on macOS.

- **Native webview events.** `will-navigate`, `did-commit-navigation`,
  `did-navigate` and `new-window-open` each passed a `_strdup`ed name and
  detail to the SDK's callback, and nothing freed them. They now go through
  `sendWebviewEvent` to the handler the SDK registers with
  `setOwnedWebviewEventHandler`, which reads and frees them. With no handler
  registered, events go to the view's handler as before. The CEF client's
  events, which this app does not use, go the same way.
- **`freeNativeString`.** The wrapper links its own C runtime (`/MT`), so it
  exports the matching `free`.

`sessionGetCookies`, `getAllDisplays` and `getPrimaryDisplay` already return a
fresh `_strdup` on every path, so the SDK patch alone stops those.
`initWebview` keeps `std::string` copies here and leaks nothing.

### Measured

On Windows 11 x64, in dev builds that differ only in the wrapper and the SDK
patch, with the idle close cut to 5 s so that every browser-fetch request built
a fresh hidden window. A census of the process's heaps (`HeapWalk`, live blocks
grouped by content) ran before and after 60 requests about 7 s apart to a local
page, then 500 calls of each display function, then 500 `cookies.get()` calls on
a partition holding 20 cookies. Copies of the wrapper's strings each step left
live:

| | stock wrapper and SDK | patched wrapper and SDK |
| --- | --- | --- |
| before | 0 | 0 |
| 60 requests | 960 strings, 24.5 KB | 0 |
| 500 `getAllDisplays()` and 500 `getPrimaryDisplay()` | 1000 strings, 149 KB | 0 |
| 500 `cookies.get()` | 500 strings, 2.2 MB | 0 |

Every request answered 200 in both, at the same speed (median 285 ms and 273
ms): without the navigation events browser-context would wait out its 3 s
fallback each time.

`umdh` does not work for this on Windows build 26300: it records no stacks, and
misses most small blocks even in a program that does nothing but leak them.

The arm64 library is built from the same patch but has not been run.

## `electrobun-2.0.7-win-proxy.patch`

Against the same file, cut on top of
`electrobun-2.0.7-win-native-strings.patch`: apply the three Windows patches
in order. Lets the app give its webviews Recorder's proxy.

Chromium can't sign in to a SOCKS5 proxy, so WebView2 can't use the user's
proxy itself. The daemon's relay stands in: a SOCKS5 proxy on 127.0.0.1 that
asks no sign-in of a program running as the same Windows user (it looks up the
connection's owning process with `GetExtendedTcpTable` and compares its token's
user), and forwards through the user's proxy.

- `setWebviewProxyServer("socks5://127.0.0.1:<port>")`, or `""` for none,
  sets what every WebView2 environment created afterwards gets:
  `--proxy-server`, `--host-resolver-rules` mapping every name but this
  computer's to "not found" (Chromium then looks nothing up itself, prefetch
  included; a SOCKS5 proxy gets host names), and
  `--force-webrtc-ip-handling-policy=disable_non_proxied_udp`. Anything but a
  SOCKS5 proxy on 127.0.0.1 is refused, so the value can't add other browser
  arguments. The wrapper logs each webview it creates that way.
- WebView2 fixes an environment's arguments, and an environment for a profile
  already in use must match the first, so `desktop/src/bun/webview-proxy.ts`
  sets it once at launch, before the first window, from `config.toml`.
  `desktop/src/bun/proxy-gate.ts` keeps windows closed while the setting says
  otherwise.

Microsoft's `WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS` would need no rebuild, but
its documentation disagrees on whether it adds to or replaces the arguments set
in code, and replacing them would silently drop Electrobun's own and the
same-origin policy fix above.

## `electrobun-2.0.7-linux-cookie-api.patch`

Against `blackboardsh/electrobun` at tag `v2.0.7`, file
`package/src/native/linux/nativeWrapper.cpp`. Makes the `Session` cookie API
work on Linux.

Same feature broken as on Windows, different cause, and it does not announce
itself: reads succeed and return plausible-looking cookies, just never the ones
that were set after the first read. Desktop platform sign-in cannot finish —
the QR scan or password is accepted, the platform sets its session cookie, and
`captureCookies()` keeps reading a jar that no longer exists, so the window
never closes and no login reaches the daemon. It also blocks the browser-context
signed-fetch relay, which round-trips its result through cookies, and blinds
`wipePartition()`'s survivor sweep into a false all-clear.

Two defects in the five `session*` exports:

1. **The wrong data manager.** `getContextForPartition()` (what webviews render
   in) and `getDataManagerForPartition()` (what the session APIs read) each built
   their *own* `WebKitWebsiteDataManager` over the same directory, cached in two
   different maps. Two managers over one directory are two independent network
   sessions: WebKitGTK's SQLite jar is loaded into memory when a manager is
   constructed and written through thereafter, so the session APIs answered from
   a snapshot frozen at whatever was on disk the first time anything touched the
   partition — and never saw a cookie set afterwards. Measured on a fresh
   partition loading a page that sets 12 cookies: a read at t=1s returned 1, and
   still returned 1 at t=18s. The session APIs now resolve the partition's web
   context and use *its* manager, so there is one per partition.

   The ordering made it look intermittent. `runPlatformLogin()` wipes the
   partition before opening the login window on a fresh sign-in, and that wipe is
   itself a session call — so it took the snapshot before the login page had
   loaded, and a first-time sign-in could never succeed while a repeat one
   sometimes could.

2. **No way to ask for the whole jar.** `sessionGetCookies` substituted
   `https://localhost` when the filter carried no `url`, so `cookies.get({})` —
   which on macOS and patched-Windows enumerates the partition — returned `[]`
   on Linux for a jar full of cookies. WebKitGTK genuinely has no "all cookies"
   call, so the fix asks the data manager which domains hold cookies
   (`webkit_website_data_manager_fetch`) and queries each in turn, merging on
   name+domain+path. Cookies scoped to a path below the root are the one thing
   this cannot reach; session cookies are not.

The patch also JSON-escapes cookie values on the way out — the same defect the
Windows patch fixed, and the same consequence: one quote or backslash produces
JSON the JS side silently reads as `[]`.

### Popups in login windows

Carried in the same patch file.

WebKitGTK opens a `window.open` popup only when the view's `create` signal
returns a new view, and the wrapper connects no handler, so every popup is
dropped. Popup sign-ins ("Sign in with Google" through Google Identity
Services, on YouNow and TiLive) then do nothing. The patch adds an opt-in
handler: `enableWebviewPopups(view)` turns it on for one view, and
`desktop/src/bun/login-popups.ts` calls it for platform sign-in views only. A
popup is a new top-level window holding a view created related to its opener,
so it shares the opener's web context (the login partition) and keeps
`window.opener`, which the sign-in reports back through. It sizes itself from
the page's window features, and it closes when the page calls `window.close()`
or when its opener is destroyed. Every other view still drops popups, so the
stream sniffer's arbitrary pages cannot open windows.

Verified against WebKitGTK 2.52 on Ubuntu 24.04 (arm64) under Xvfb, using a harness
that runs the patched handler. A page opened a 420x300 popup on another origin.
The popup's `postMessage` reached `window.opener`, its cookie landed in the
opener's partition, and `window.close()` destroyed the window. With popups
left disabled, `window.open` returned null.

### The built artefact

`desktop/native/linux-x64/libNativeWrapper.so` is the patched build, committed
deliberately (`.gitignore` has an exception for it) because a Linux build
without it silently ships a sign-in flow that cannot finish.
`scripts/vendor-native.ts` copies it into the assembled bundle during
Electrobun's `postBuild` hook, which runs for dev builds too, and fails the
build rather than falling back, or when
`desktop/native/linux-x64/ELECTROBUN_VERSION` is not the release being built.
The committed copy is the `v2.0.7` build (SHA-256
`b1e769c6718307bf4631b292cb9743b744b04a7c272483db9d13f16a8b882943`, from
`ecf2f0ca8d273c49f51907b26d86178669a0ecec`), built by workflow run 49819337317
with this patch and `electrobun-2.0.7-linux-native-strings.patch` (below).

### Rebuilding

`.github/workflows/electrobun-native-linux.yml` checks out the pinned electrobun
tag, applies this patch and then `electrobun-<version>-linux-native-strings.patch`,
builds with Hutch on `ubuntu-24.04`, and uploads `libNativeWrapper.so` as an
artifact. It runs by hand from the Actions tab, and by itself on a pull request
that changes a Linux patch. Commit the artifact to `desktop/native/linux-x64/`
and set `ELECTROBUN_VERSION`.

The committed artefact should come from that workflow rather than a local build,
so its glibc baseline (2.38) matches upstream's own 2.0.7 Linux libraries.

**Iterating on the patch locally** is much faster than a CI round trip, and only
needs headers — the GTK-only wrapper compiles against CEF but does not link it,
so there is no need for electrobun's full vendoring (Hutch, a zig toolchain and
the CEF binary distribution). The CEF and dawn versions below are 2.0.7's
(`package/src/shared/cef-version.ts`, `package/src/shared/build-dependencies.ts`):

    sudo apt install build-essential cmake pkg-config libgtk-3-dev \
        libwebkit2gtk-4.1-dev libayatana-appindicator3-dev librsvg2-dev \
        libx11-dev libxext-dev

    git clone --depth 1 --branch v2.0.7 \
        https://github.com/blackboardsh/electrobun.git src
    cd src/package
    # CEF headers only (~4MB of a ~150MB stream), and the dawn headers
    mkdir -p vendors/cef && curl -sL \
      "https://cef-builds.spotifycdn.com/cef_binary_156.0.7%2Bg47dbc1d%2Bchromium-156.0.8078.17_linux64_minimal.tar.bz2" \
      | tar -xj --strip-components=1 -C vendors/cef --wildcards "*/include/*"
    mkdir -p vendors/wgpu && curl -sL \
      "https://electrobun-artifacts.blackboard.sh/electrobun-dawn/releases/0.2.7/electrobun-dawn-linux-x64.tar.gz" \
      | tar -xz -C vendors/wgpu
    # libasar.so from the bin/ of any Linux build of the app
    cp <app>/bin/libasar.so vendors/

Then compile and link (seconds per iteration):

    mkdir -p src/native/linux/build src/native/build
    for f in nativeWrapper wayland_screen_capture wayland_pipewire_capture; do
        g++ -c -std=c++20 -fPIC $(pkg-config --cflags webkit2gtk-4.1 gtk+-3.0 \
            ayatana-appindicator3-0.1) -Ivendors/cef -Ivendors/wgpu/linux-x64/include \
            -o src/native/linux/build/$f.o src/native/linux/$f.cpp
    done
    g++ -shared -o src/native/build/libNativeWrapper.so \
        src/native/linux/build/{nativeWrapper,wayland_screen_capture,wayland_pipewire_capture}.o \
        vendors/libasar.so \
        $(pkg-config --libs webkit2gtk-4.1 gtk+-3.0 ayatana-appindicator3-0.1) \
        -ldl -lpthread

Drop the result into a built app's `bin/` to test it. Expect deprecation
warnings from electrobun's own GTK and appindicator calls; they are pre-existing.

When bumping electrobun, re-cut the patch against the new tag, rebuild, and set
`ELECTROBUN_VERSION`.

## `electrobun-2.0.7-linux-native-strings.patch`

Same file as `electrobun-2.0.7-linux-cookie-api.patch` and cut on top of it, so
it applies second. The Linux half of the macOS patch below, with the same two
exports (`freeNativeString`, `setOwnedWebviewEventHandler`) and the same
`sendWebviewEvent`; the reasons for that design are there.

1. **Native webview events.** `will-navigate` and `new-window-open` passed a
   `strdup`ed name and detail that nothing freed. They now go to the owned
   handler, which frees them.
2. **Load events.** `load-*`, `did-commit-navigation` and `did-navigate` passed
   WebKitGTK's own URL pointer. That does not leak, but Bun reads it later, on
   the JS thread, when WebKitGTK may have replaced the string. They now send a
   copy through the same handler. A stale URL was never observed: over 8
   requests both builds delivered the same events with the same URLs.

`sessionGetCookies`, `getAllDisplays` and `getPrimaryDisplay` already return a
fresh `strdup` on every path, so the SDK patch alone stops those. `initWebview`
does not copy its arguments with `strdup` here. `clipboardReadText`,
`clipboardAvailableFormats` and `getTrayBounds` return a `strdup` the SDK still
does not free; the app calls none of them.

### Measured

On an x64 Ubuntu 26.04 machine (WebKitGTK 2.52) under Xvfb, with the idle close
cut to 5 s so every browser-fetch request built a fresh hidden window. The dev
build ran under `heaptrack`, with 60 requests about 7 s apart to a local page.
Counted are the strings still allocated at the end that the wrapper had
`strdup`ed. Every request answered 200.

| | no requests | after 60 requests |
| --- | --- | --- |
| stock wrapper and SDK | 2 blocks, 67 B | 362 blocks, 10.5 KB |
| patched wrapper and SDK | 0 | 0 |

That is six small strings per request, all from `will-navigate`. The process
itself grew about 11 MB over the run on both builds, so these strings are not
what drives its memory.

The returned strings, from a bare `bun` process that read a ten-cookie jar 501
times, `getAllDisplays` 501 times and `getPrimaryDisplay` 500 times:

| | leaked |
| --- | --- |
| stock wrapper | 1502 blocks, 1.24 MB (1.10 MB of it cookie jars) |
| patched wrapper and `freeNativeString` | 0 |

The built artefact and how to rebuild it are in the cookie-api section above.

## `electrobun-2.0.7-macos-native-strings.patch`

Against `blackboardsh/electrobun` at tag `v2.0.7`, file
`package/src/native/macos/nativeWrapper.mm`. Stops the macOS wrapper leaking
the strings it hands to the SDK, which grew the app a little with every hidden
fetch, login or page-check window it built (issue 227). Those windows close
after a minute idle and are rebuilt on the next request. It also makes
`sessionSetCookie` keep a cookie's HttpOnly flag (item 4).

1. **Webview init strings.** `initWebview` `strdup`ed the URL, partition, both
   preload scripts (Electrobun's own is about 5 KB) and views root of every
   webview, and nothing freed them: about 6.6 KB per webview. Each view now
   keeps `std::string` copies for its deferred creation block, and
   `initWebview` passes the caller's strings through.

2. **Native webview events.** Every native event (`will-navigate`,
   `did-navigate`, `did-commit-navigation`, `new-window-open`, downloads)
   passed a `strdup`ed name and detail to the SDK's callback, and nothing freed
   them: about 11 strings per browser-context request. The wrapper cannot free
   them after the call returns, because Bun 1.4 reads a threadsafe callback's
   `cstring` arguments later, on the JS thread (a pthread that frees right
   after the call hands JS garbage). The SDK cannot free them from that
   callback either, because core's `dispatchStoredWebviewEvent` calls the same
   one with strings it frees itself. So the wrapper now sends its own events
   through `sendWebviewEvent`, to a separate handler the SDK registers with
   `setOwnedWebviewEventHandler`, which reads and frees them
   (`freeNativeString`). With no handler registered, events go to the view's
   handler as before. The CEF client's frees on a 1 s timer go too.

3. **`sessionGetCookies` answering late.** When `getAllCookies` outlasted the
   5 s wait, the caller got the `"[]"` placeholder, and the late answer then
   freed that pointer and replaced it: a double free as soon as the SDK frees
   what it is given. The answer is now kept under a lock and dropped once the
   wait has given up, and the caller always gets its own copy.

4. **`sessionSetCookie` dropping HttpOnly.** The cookie it built never
   carried HttpOnly, and WebKit's cookie store ignores a cookie without it
   that would replace an HttpOnly one, while still reporting success. So
   `keepSessionCookies` could not date an HttpOnly session cookie (CHZZK's
   `NID_AUT`, FC2 Live's `fcus`), and those logins ended with the app. The
   flag now goes on the cookie when the caller sets `httpOnly`, as the
   Windows and Linux wrappers already do.

`getAllDisplays` and `getPrimaryDisplay` already return a fresh `strdup` on
every path, so the SDK patch alone stops those. `getCursorScreenPoint` returns
thread-local storage and must not be freed.

### Measured

On a macOS arm64 dev build (with the fixes for issue 227 in the app), with the
idle close cut to 5 s so every browser-fetch request built a fresh hidden
window, `leaks` was run before and after 60 requests about 7 s apart. The
requests were sent on the browser-fetch subject to a local page.

| | leaked before | leaked after 60 requests |
| --- | --- | --- |
| stock wrapper and SDK | 221 blocks, 164 KB | 1512 blocks, 595 KB |
| patched wrapper and SDK | 0 | 0 |

The stock build leaked about 7.2 KB per request: a 5 KB and a 1.5 KB block
(the two preload scripts) and about 20 small ones (URL, partition, event
strings). Its count before the run also held eight blocks of 1.8 to 48 KB (80
KB in all), most likely the jars the login refresh read at startup (`leaks`
cannot show this build's contents). The patched build's count was 0 both
times, after the same startup refresh. Every request still answered 200, so the navigation events that
browser-context waits on arrive through the new handler.

`cookies.get()` alone, read from a bare `bun` process 500 times: one leaked
block per read with the stock wrapper, none with the patched one and
`freeNativeString`.

The late-answer race in `sessionGetCookies` is fixed by inspection only: an
empty store answers in-process, so pausing WebKit's network process could not
force it outside the app.

### The built artefact

`desktop/native/macos-arm64/libNativeWrapper.dylib` and
`desktop/native/macos-x64/libNativeWrapper.dylib` are the patched builds,
committed deliberately (`.gitignore` has exceptions for them) because the
patched SDK declares exports only they have: a macOS build with the stock
library would not load its wrapper at all. `scripts/vendor-native.ts` copies
the one for the build's architecture over the stock library in
`Contents/MacOS` during the `postBuild` hook, before Hutch signs the bundle,
and fails the build rather than falling back, or when `ELECTROBUN_VERSION`
beside it is not the release being built.

The committed copies are `v2.0.7` builds, from
`ecf2f0ca8d273c49f51907b26d86178669a0ecec` with this patch applied, built by
workflow run 49791180099:

- x64: SHA-256 `11a55b748f51eb30d12ef5f3fba8c2f3ea1c786017baa4e1df29cdd04d8e68db`.
- arm64: SHA-256 `29012c1e1005b56e6dfc48908e212d52c02ccd2a3dd78789e104206bf3982401`.

### Rebuilding

`.github/workflows/electrobun-native-macos.yml` checks out the pinned electrobun
tag, applies this patch and builds with Hutch on upstream's own macOS runners,
one per architecture. It runs by hand from the Actions tab, and by itself on a
pull request that changes this patch. Commit each artifact to
`desktop/native/macos-<arch>/`.

**Iterating locally** needs no Hutch: only CEF's headers and its C++ wrapper
library, the dawn headers, and `libasar.dylib` from any macOS build of the app.
Versions are 2.0.7's (`package/src/shared/cef-version.ts`,
`package/src/shared/build-dependencies.ts`):

    git clone --depth 1 --branch v2.0.7 \
        https://github.com/blackboardsh/electrobun.git src
    git -C src apply ../recorder/patches/electrobun-2.0.7-macos-native-strings.patch
    mkdir cef wgpu
    curl -sL "https://cef-builds.spotifycdn.com/cef_binary_156.0.7%2Bg47dbc1d%2Bchromium-156.0.8078.17_macosarm64_minimal.tar.bz2" \
        | tar -xj --strip-components=1 -C cef
    curl -sL "https://electrobun-artifacts.blackboard.sh/electrobun-dawn/releases/0.2.7/electrobun-dawn-darwin-arm64.tar.gz" \
        | tar -xz -C wgpu
    cp "<app>/Contents/MacOS/libasar.dylib" .

Build CEF's `libcef_dll_wrapper` (its CMake project, or every `.cc` and `.mm`
under `cef/libcef_dll` compiled with `-I cef -DWRAPPING_CEF_SHARED
-std=c++20 -fno-exceptions -fno-rtti` and archived with `libtool -static`),
then the wrapper itself, as upstream's `buildNative()` does:

    FLAGS="-arch arm64 -mmacosx-version-min=14.0"
    xcrun clang++ -c src/package/src/native/macos/nativeWrapper.mm -o nativeWrapper.o $FLAGS \
        -fobjc-arc -fno-objc-msgsend-selector-stubs -Icef -Iwgpu/darwin-arm64/include -std=c++20
    xcrun clang++ $FLAGS -shared -o libNativeWrapper.dylib nativeWrapper.o libasar.dylib \
        -framework Cocoa -framework WebKit -framework QuartzCore -framework Metal \
        -framework MetalKit -framework UserNotifications -Fcef/Release \
        -weak_framework 'Chromium Embedded Framework' -L<dir of libcef_dll_wrapper.a> \
        -lcef_dll_wrapper -stdlib=libc++ \
        -install_name @executable_path/libNativeWrapper.dylib -Wl,-rpath,@executable_path

Its exports should be the stock library's plus `freeNativeString` and
`setOwnedWebviewEventHandler` (`nm -gU`). Put it in
`desktop/native/macos-arm64/` and run a dev build to test it; ship the
workflow's builds.

When bumping electrobun, re-cut this patch and the SDK one against the new tag,
rebuild, and update the checksums, commit hash and `ELECTROBUN_VERSION`.
