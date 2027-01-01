import {
  CircleArrowUp,
  Cpu,
  Download,
  Film,
  Info,
  KeyRound,
  Settings2,
  Video,
} from "lucide-react"

// Named so the sidebar can hang the running/queued badge on this entry
// without matching a URL string twice.
const encodingItem = {
  title: "Encoding",
  url: "#/encoding",
  icon: Cpu,
};

// Named so the sidebar can hide it while sharing is closed and hang the
// queued count on it.
const downloadsItem = {
  title: "Downloads",
  url: "#/downloads",
  icon: Download,
};

// Named so the sidebar can hang the expired-login dot on it.
const accountsItem = {
  title: "Accounts",
  url: "#/accounts",
  icon: KeyRound,
};

export const sidebarItems = {
  navMain: [
    {
      title: "Dashboard",
      url: "#/dashboard",
      icon: Video,
    },
    {
      title: "VOD Archive",
      url: "#/vods",
      icon: Film,
    },
    downloadsItem,
    encodingItem,
    accountsItem,
  ],
  navEncoding: encodingItem,
  navDownloads: downloadsItem,
  navAccounts: accountsItem,
  // Its own top-level item (rendered between navMain and navSettings). The
  // sidebar shows a badge on it when an app or daemon update is available.
  navUpdate: {
    title: "Update",
    url: "#/update",
    icon: CircleArrowUp,
  },
  navSettings: [
    {
      title: "Settings",
      url: "#/settings/general",
      icon: Settings2,
      items: [
        {
          title: "General",
          url: "#/settings/general",
        },
        {
          title: "Files",
          url: "#/settings/files",
        },
        {
          title: "Cleanup",
          url: "#/settings/cleanup",
        },
        // Shown only where sign-in is (see SHARING_OPEN in state/sharing).
        {
          title: "Sharing",
          url: "#/settings/sharing",
        },
        {
          title: "Recording",
          url: "#/settings/recording",
        },
        {
          title: "Processing",
          url: "#/settings/processing",
        },
        // Shown only in the desktop app (capabilities.proxySettings).
        {
          title: "Network",
          url: "#/settings/network",
        },
      ],
    },
  ],
  navAbout: {
    title: "About",
    url: "#/about",
    icon: Info,
  },
}