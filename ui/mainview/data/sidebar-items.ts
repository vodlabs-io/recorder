import {
  CircleArrowUp,
  Cpu,
  Film,
  Info,
  KeyRound,
  Settings2,
  Video,
} from "lucide-react"
import { i18n } from "@/i18n"

// Titles are getters, so each read follows the active language.
const t = i18n.getFixedT(null, "common")

// Named so the sidebar can hang the running/queued badge on this entry
// without matching a URL string twice.
const encodingItem = {
  get title() {
    return t("nav.encoding")
  },
  url: "#/encoding",
  icon: Cpu,
};

// Named so the sidebar can hang the expired-login dot on it.
const accountsItem = {
  get title() {
    return t("nav.accounts")
  },
  url: "#/accounts",
  icon: KeyRound,
};

export const sidebarItems = {
  navMain: [
    {
      get title() {
        return t("nav.dashboard")
      },
      url: "#/dashboard",
      icon: Video,
    },
    {
      get title() {
        return t("nav.vods")
      },
      url: "#/vods",
      icon: Film,
    },
    encodingItem,
    accountsItem,
  ],
  navEncoding: encodingItem,
  navAccounts: accountsItem,
  // Its own top-level item (rendered between navMain and navSettings). The
  // sidebar shows a badge on it when an app or daemon update is available.
  navUpdate: {
    get title() {
      return t("nav.update")
    },
    url: "#/update",
    icon: CircleArrowUp,
  },
  navSettings: [
    {
      get title() {
        return t("nav.settings")
      },
      url: "#/settings/general",
      icon: Settings2,
      items: [
        {
          get title() {
            return t("nav.general")
          },
          url: "#/settings/general",
        },
        {
          get title() {
            return t("nav.files")
          },
          url: "#/settings/files",
        },
        {
          get title() {
            return t("nav.cleanup")
          },
          url: "#/settings/cleanup",
        },
        // Shown only where sign-in is (see SHARING_OPEN in state/sharing).
        {
          get title() {
            return t("nav.sharing")
          },
          url: "#/settings/sharing",
        },
        {
          get title() {
            return t("nav.recording")
          },
          url: "#/settings/recording",
        },
        {
          get title() {
            return t("nav.processing")
          },
          url: "#/settings/processing",
        },
      ],
    },
  ],
  navAbout: {
    get title() {
      return t("nav.about")
    },
    url: "#/about",
    icon: Info,
  },
}