import type { RPCSchema } from "electrobun/rpc";
import type {
  VODDeleteManyResponse,
  VODCancelMovesResponse,
  AddStreamerParams,
  AddStreamerResult,
  AddStreamersParams,
  AddStreamersResult,
  AppIntent,
  CloudIntervals,
  ConnectionInfo,
  DaemonInfo,
  EncodeJob,
  EncodeQueue,
  EncoderList,
  FollowsResult,
  PlatformInfo,
  QuitPrompt,
  SetPlatformLoginParams,
  SetStreamerOptionsParams,
  StreamerRef,
  StreamersSnapshot,
  UpdateState,
  StartAtLogin,
  GoogleSignInState,
  StorageRecheck,
  UserConfig,
  ErrorReportsState,
  BugReportRequest,
  BugReportResult,
  ProxySaveResult,
  ProxySettings,
  ProxyState,
  ProxyTestResult,
  VODListPage,
  VODPreviews,
} from "../../shared/types";

// AppRPCType is the Electrobun RPC schema between the bun process and the
// desktop webview. Desktop-only: the Web UI talks to the daemon
// directly and never sees this schema. The data types it carries live in
// shared/types.ts.
export type AppRPCType = {
  bun: RPCSchema<{
    requests: {
      // Native helpers
      chooseDirectory: {
        params: { startingFolder?: string };
        response: string | null;
      };
      openExternal: { params: { url: string }; response: boolean };
      openPath: { params: { path: string }; response: boolean };
      // Daemon queries
      getConnection: { params: {}; response: ConnectionInfo };
      getSnapshot: { params: {}; response: StreamersSnapshot };
      getPlatforms: { params: {}; response: PlatformInfo[] };
      getCloudIntervals: { params: {}; response: CloudIntervals };
      getInfo: { params: {}; response: DaemonInfo };
      // The desktop app's own log file (the daemon's paths come from getInfo).
      getDesktopLogPath: { params: {}; response: string };
      getConfig: { params: {}; response: UserConfig };
      setConfig: { params: UserConfig; response: UserConfig };
      // Error and bug reports (the daemon's reports.* subjects). The host
      // follows the answer for its own error reports.
      getErrorReports: { params: {}; response: ErrorReportsState };
      setErrorReports: { params: { enabled: boolean }; response: ErrorReportsState };
      sendBugReport: { params: BugReportRequest; response: BugReportResult };
      // The recorder's own proxy (the daemon's proxy.* subjects).
      getProxy: { params: {}; response: ProxyState };
      setProxy: { params: ProxySettings; response: ProxySaveResult };
      testProxy: { params: { settings: ProxySettings | null }; response: ProxyTestResult };
      forgetProxyLogin: { params: {}; response: ProxySaveResult };
      // Samples the Storage roots now (the daemon's storage.recheck).
      recheckStorage: { params: {}; response: StorageRecheck };
      retryConnect: { params: {}; response: ConnectionInfo };
      // Start at login. The response is what the OS holds after the change,
      // which is not always what was asked for — see desktop/src/bun/start-at-login.
      getStartAtLogin: { params: {}; response: StartAtLogin };
      setStartAtLogin: { params: { enabled: boolean }; response: StartAtLogin };
      // Third-party platform logins (Accounts page). PRIVACY: platformLogin opens
      // a webview to the platform's login page, captures the resulting cookies
      // (incl. HttpOnly) from that webview's own session, and hands them to the
      // LOCAL daemon — they are never sent to the vodlabs cloud. Resolves true if
      // a login was captured, false if the user closed the window first.
      // setPlatformCookies is the advanced paste path; signOutPlatform removes the
      // stored login and clears the login webview's session data.
      // fresh starts it signed out, for a login the platform turned away.
      platformLogin: { params: { platform: string; fresh?: boolean }; response: boolean };
      setPlatformCookies: { params: SetPlatformLoginParams; response: boolean };
      signOutPlatform: { params: { platform: string }; response: boolean };
      // One page of who the user follows on a platform they are signed in to.
      // PRIVACY: shown to the user, and kept nowhere.
      getFollows: { params: { platform: string; page?: string }; response: FollowsResult };
      // The Google sign-in the platform sign-in windows share (see
      // desktop/src/bun/google-sign-in.ts). Turning sharing off forgets it.
      getGoogleSignIn: { params: {}; response: GoogleSignInState };
      setGoogleSignInShared: { params: { shared: boolean }; response: GoogleSignInState };
      forgetGoogleSignIn: { params: {}; response: GoogleSignInState };
      // Updates (app + daemon as one unit). getUpdateState pulls the current
      // state on mount; checkUpdates forces a re-check of both halves (each
      // auto-downloads what it finds, with progress arriving via the
      // updateStateChanged push); installUpdates restarts the daemon onto its
      // new binary and then installs the app build and relaunches (so it
      // resolves just before the process exits, if the app half had anything).
      getUpdateState: { params: {}; response: UpdateState };
      checkUpdates: { params: {}; response: UpdateState };
      installUpdates: { params: {}; response: boolean };
      // Quit flow. getQuitPrompt lets a freshly-opened window pull a pending
      // prompt it missed (the push below may fire before the webview mounts).
      // confirm = graceful shutdown, force = skip pending processing, cancel =
      // keep running. Each resolves true once acted on.
      getQuitPrompt: { params: {}; response: QuitPrompt | null };
      confirmQuit: { params: {}; response: boolean };
      forceQuit: { params: {}; response: boolean };
      cancelQuit: { params: {}; response: boolean };
      // Takes (and clears) what the host last asked the UI to show. Pulled on
      // mount and on appIntentPending, so a request reaches a window opened for
      // it exactly once.
      takeAppIntent: { params: {}; response: AppIntent | null };
      // Streamer mutations (resolve to a status string from the daemon)
      addStreamer: { params: AddStreamerParams; response: AddStreamerResult };
      addStreamers: { params: AddStreamersParams; response: AddStreamersResult };
      removeStreamer: { params: StreamerRef; response: string };
      removeAllStreamers: { params: {}; response: string };
      disableStreamer: { params: StreamerRef; response: string };
      disableAllStreamers: { params: {}; response: string };
      enableStreamer: { params: StreamerRef; response: string };
      enableAllStreamers: { params: {}; response: string };
      finishRecording: { params: StreamerRef; response: string };
      checkStreamer: { params: StreamerRef; response: string };
      setStreamerOptions: { params: SetStreamerOptionsParams; response: string };
      // VOD Archive. listVodsPage proxies one page of the daemon's listing
      // (the paging loop lives in the webview, so it can render pages as they
      // arrive); getRecordingThumbnail resolves to base64 JPEG bytes.
      listVodsPage: {
        params: { offset: number; limit: number; rescan?: boolean };
        response: VODListPage;
      };
      getRecordingThumbnail: {
        params: { dir: string; file: string; session?: boolean };
        response: string;
      };
      getVodPreviews: {
        params: { dir: string; file: string };
        response: VODPreviews;
      };
      getContactSheet: {
        params: { dir: string };
        response: string;
      };
      getVodMediaBase: { params: {}; response: string };
      deleteVOD: {
        params: { dir: string; include_protected?: boolean };
        response: string;
      };
      deleteVODs: {
        params: { dirs: string[]; include_protected?: boolean };
        response: VODDeleteManyResponse;
      };
      // Favorites, protection and automatic cleanup: a daemon proxy limited to
      // the retention.* subjects and vods.mark (see RETENTION_SUBJECTS).
      retentionRequest: {
        params: { subject: string; payload: unknown };
        response: unknown;
      };
      // VodLabs sign-in and Sharing: a daemon proxy limited to the
      // cloud.link.* and share.* subjects (see SHARING_SUBJECTS).
      sharingRequest: {
        params: { subject: string; payload: unknown };
        response: unknown;
      };
      // The Download queue: a daemon proxy limited to the download.*
      // subjects (see DOWNLOAD_SUBJECTS).
      downloadRequest: {
        params: { subject: string; payload: unknown };
        response: unknown;
      };
      // Tags: a daemon proxy limited to the tags.* subjects (see
      // TAGS_SUBJECTS).
      tagsRequest: {
        params: { subject: string; payload: unknown };
        response: unknown;
      };
      cancelMoves: {
        params: { platform?: string; username?: string };
        response: VODCancelMovesResponse;
      };
      // Encode queue (VOD file merging): plain daemon proxies. Live queue
      // rev/progress ride the streamersChanged snapshot (snapshot.encode).
      enqueueMerge: {
        params: { dir: string; deleteParts: boolean };
        response: EncodeJob;
      };
      enqueueConvert: {
        params: { dir: string; deleteOriginal: boolean };
        response: EncodeJob;
      };
      listEncodeQueue: { params: {}; response: EncodeQueue };
      removeEncodeJob: { params: { id: number }; response: boolean };
      reorderEncodeJob: {
        params: { id: number; direction: "up" | "down" | "top" };
        response: boolean;
      };
      cancelEncodeJob: { params: { id: number }; response: boolean };
      retryEncodeJob: { params: { id: number }; response: boolean };
      setEncodeQueuePaused: { params: { paused: boolean }; response: boolean };
      listEncoders: { params: { refresh?: boolean }; response: EncoderList };
    };
    // Webview → bun. The page's visibility (Page Visibility API) changed. While
    // the window is hidden the OS suspends the webview and buffers pushes, so bun
    // pauses streamer pushes while hidden and flushes once on becoming visible.
    messages: {
      viewVisibilityChanged: { visible: boolean };
    };
  }>;
  webview: RPCSchema<{
    requests: {};
    // Bun → webview push. A side's `messages` are the ones it RECEIVES, so these
    // live under `webview` and the bun process emits them via rpc.send.*.
    messages: {
      streamersChanged: StreamersSnapshot;
      connectionChanged: ConnectionInfo;
      // Bun asks the webview to show the quit dialog (daemon has work in flight).
      quitRequested: QuitPrompt;
      // Live update state for both halves plus the install sequence
      // (checking → downloading → ready → restarting-daemon → installing-app).
      updateStateChanged: UpdateState;
      // The daemon's VOD Archive contents changed (rides the daemon.vods_rev
      // KV key); an open VOD Archive screen re-pulls the listing.
      recordingsChanged: {};
      // The host has an AppIntent waiting; see takeAppIntent.
      appIntentPending: {};
    };
  }>;
};
