import * as React from "react"
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarRail,
  SidebarGroup,
  SidebarMenu,
  SidebarMenuBadge,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarMenuSub,
  SidebarMenuSubButton,
  SidebarMenuSubItem,
} from "@/components/ui/sidebar"
import { useLocation } from 'react-router-dom'
import { sidebarItems } from "@/data/sidebar-items";
import { appStore } from "@/state/app-state";
import { selectUpdateAvailable } from "@/state/update";
import { selectStorageNeedsAttention } from "@/components/storage-space";
import { expiredLogins, refusedLogins } from "@shared/daemon/logins";
import { getDaemonClient } from "@/lib/daemon";
import { NavUser } from "@/components/nav-user";
import { useSharingVisible } from "@/state/sharing";
import { LogOut } from "lucide-react";

// AttentionDot marks a tab with something to deal with. Yellow whatever the
// severity: a red dot means recording.
function AttentionDot() {
  return <span className="ml-auto inline-flex h-2 w-2 shrink-0 rounded-full bg-yellow-500" />
}

export function AppSidebar({ ...props }: React.ComponentProps<typeof Sidebar>) {

  const location = useLocation();

  // Badge on the Update tab when either half has a newer version in hand.
  // Shared with the Update screen so the two can't disagree.
  const updateAvailable = appStore(selectUpdateAvailable);
  // Count on the Encoding tab of the jobs running or still waiting.
  const encodePending = appStore((s) => s.encode.pending);
  // Dot on Settings → Files when a storage root is low, full or unreachable.
  // The settings sub-menu is always expanded, so the parent needs no copy.
  const storageAttention = appStore(selectStorageNeedsAttention);
  // Dot on Settings → Cleanup when cleanup paused or can't do what it is set to.
  const cleanupAttention = appStore((s) => (s.daemon.retention?.attention.length ?? 0) > 0);
  // Dot on Accounts when a stored login needs signing in again, or another
  // account.
  const loginExpired = appStore(
    (s) => expiredLogins(s.accounts).length > 0 || refusedLogins(s.accounts).length > 0,
  );
  const encodingURL = sidebarItems.navEncoding.url;
  const updateItem = sidebarItems.navUpdate;
  const aboutItem = sidebarItems.navAbout;
  const client = getDaemonClient();
  // Settings › Sharing shows only where sign-in does (see SHARING_OPEN).
  const sharingVisible = useSharingVisible();
  // Downloads shows with sharing, and stays while anything is still queued
  // so a download started before sharing closed can be seen through.
  const downloadsPending = appStore((s) => s.downloads.pending);
  const downloadsURL = sidebarItems.navDownloads.url;
  const downloadsVisible = sharingVisible || downloadsPending > 0;
  // Settings › Network is the desktop app's; a dot while the proxy fails.
  const networkVisible = client.capabilities.proxySettings;
  const proxyFailing = appStore((s) => s.daemon.proxy?.enabled === true && s.daemon.proxy.state === "failing");

  return (
    <Sidebar collapsible="offcanvas" {...props}>
      <SidebarContent>
        <SidebarGroup>
          <SidebarMenu>
            {sidebarItems.navMain.filter((item) => downloadsVisible || item.url !== downloadsURL).map((item) => (
              <SidebarMenuItem key={item.title}>
                  <SidebarMenuButton
                    className="cursor-default"
                    tooltip={item.title}
                    isActive = {location.pathname == item.url.substring(1)}
                    render={
                      <a href={item.url}>
                        {item.icon && <item.icon />}
                        <span>{item.title}</span>
                        {item.url === sidebarItems.navAccounts.url && loginExpired && <AttentionDot />}
                      </a>
                    }
                  />
                  {item.url === encodingURL && encodePending > 0 && (
                    // SidebarMenuBadge recolors its text on hover and on the
                    // active row, which on a filled pill turns the count
                    // invisible; pin the foreground in both states.
                    <SidebarMenuBadge className="bg-primary text-primary-foreground peer-hover/menu-button:text-primary-foreground peer-data-active/menu-button:text-primary-foreground">
                      {encodePending}
                    </SidebarMenuBadge>
                  )}
                  {item.url === downloadsURL && downloadsPending > 0 && (
                    <SidebarMenuBadge className="bg-primary text-primary-foreground peer-hover/menu-button:text-primary-foreground peer-data-active/menu-button:text-primary-foreground">
                      {downloadsPending}
                    </SidebarMenuBadge>
                  )}
              </SidebarMenuItem>
            ))}
            <SidebarMenuItem key={updateItem.title}>
              <SidebarMenuButton
                className="cursor-default"
                tooltip={updateItem.title}
                isActive = {location.pathname == updateItem.url.substring(1)}
                render={
                  <a href={updateItem.url}>
                    <updateItem.icon />
                    <span>{updateItem.title}</span>
                    {updateAvailable && <AttentionDot />}
                  </a>
                }
              />
            </SidebarMenuItem>
            {sidebarItems.navSettings.map((item) => (
              <SidebarMenuItem key={item.title}>
                  <SidebarMenuButton
                    className="cursor-default"
                    tooltip={item.title}
                    render={
                      <a href={item.url}>
                        {item.icon && <item.icon />}
                        <span>{item.title}</span>
                      </a>
                    }
                  />
                  <SidebarMenuSub>
                    {item.items?.filter((subItem) =>
                      (sharingVisible || !subItem.url.endsWith("/sharing")) &&
                      (networkVisible || !subItem.url.endsWith("/network"))).map((subItem) => (
                      <SidebarMenuSubItem key={subItem.title}>
                        <SidebarMenuSubButton
                          className="cursor-default"
                          isActive = {location.pathname == subItem.url.substring(1)}
                          render={
                            <a href={subItem.url}>
                              <span>{subItem.title}</span>
                              {subItem.url.endsWith("/files") && storageAttention && <AttentionDot />}
                              {subItem.url.endsWith("/cleanup") && cleanupAttention && <AttentionDot />}
                              {subItem.url.endsWith("/network") && proxyFailing && <AttentionDot />}
                            </a>
                          }
                        />
                      </SidebarMenuSubItem>
                    ))}
                  </SidebarMenuSub>
              </SidebarMenuItem>
            ))}
            <SidebarMenuItem key={aboutItem.title}>
              <SidebarMenuButton
                className="cursor-default"
                tooltip={aboutItem.title}
                isActive = {location.pathname == aboutItem.url.substring(1)}
                render={
                  <a href={aboutItem.url}>
                    <aboutItem.icon />
                    <span>{aboutItem.title}</span>
                  </a>
                }
              />
            </SidebarMenuItem>
          </SidebarMenu>
        </SidebarGroup>
      </SidebarContent>
      <SidebarFooter>
        <NavUser />
        {client.capabilities.webSession && (
          <SidebarMenu>
            <SidebarMenuItem>
              <SidebarMenuButton
                className="cursor-default"
                tooltip="Sign out"
                onClick={() => void client.signOut()}
              >
                <LogOut />
                <span>Sign out</span>
              </SidebarMenuButton>
            </SidebarMenuItem>
          </SidebarMenu>
        )}
      </SidebarFooter>
      <SidebarRail />
    </Sidebar>
  )
}
