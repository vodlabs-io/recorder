# Signing in to platforms

Some streams can only be watched with an account: 18+ streams, subscriber-only
streams, or higher qualities that a platform keeps for signed-in viewers. To
record those, sign the recorder in to the platform with your own account.

[Supported platforms](platforms.md) marks the platforms that support sign-in,
and the few that record nothing without it. You don't need it for anything
else.

## What signing in unlocks

A login lets the recorder see what that account may watch, no more:

- **Bilibili**: the streamer's original quality. Signed out, Bilibili serves
  at most 720p.
- **CHZZK**: 19+ broadcasts, with a Naver account that has completed CHZZK's
  identity verification. A signed-in account without it still can't watch them.
- **SOOP**: adults-only broadcasts, with an age-verified account, and
  subscriber-only broadcasts of the streamers that account subscribes to.
- **FC2 Live**: channels open only to signed-in viewers. Paid, premium and
  ticketed broadcasts stay locked.
- **SWAG**: ticketed shows and private shows your account has paid for. The
  recorder never buys anything: a show your account hasn't paid for stays
  locked. Sign in to your own account, not as a guest. If SWAG rejects the
  login, free streams still record signed out.

## What happens to your login

Your login stays on this device. The recorder stores it encrypted, in your
system keychain where one is available, and never sends it to VodLabs. It is
used only for requests your own recorder makes to that platform, and only for
the streamers you follow: the checks your recorder runs for other users never
use it. [What the recorder sends to VodLabs](data.md) explains how this is
enforced.

### If your logins are locked

A recorder that starts before your keychain is unlocked, such as one started
at boot on Linux, can't read logins whose key is in that keychain. It keeps
them, records without them, and starts using them within two minutes of the
keychain being unlocked, which usually happens when you sign in to your
desktop. Until then `vod login list` says the logins are locked, and you can't
add or remove one.

On a machine where nobody signs in to a desktop, delete the file that
`vod login list` names and sign in to the platforms again while the keychain is
locked. The recorder then keeps the key [outside the
keychain](data.md#what-stays-on-your-device), and the logins survive a restart.

## In the desktop app

Open **Accounts** and click **Sign in** next to the platform. The platform's
own sign-in page opens in a window. Sign in as you normally would; the window
closes when you're done, and the platform shows as signed in.

Bigo shows a warning first: its website can stop showing an account any rooms
after it has looked many up, so sign in with a spare Bigo account, not the one
you watch with. `vod login bigo` prints the same warning.

The app keeps the login fresh in the background. If a platform signs you out
anyway, the account shows **Sign in again**; click it and sign in once more.

If the platform stops showing your account any streams, the account shows
**Account refused** instead. Signing in again with the same account won't
change that: click **Use another account** and sign in with a different one.

**Sign out** deletes the stored login and the app's browsing data for that
platform.

### Signing in with Google

Each platform's sign-in window keeps its own browsing data, so by default you
sign in to Google again in every window, and again whenever you click **Sign
in again**. If you use the same Google account on several platforms, turn on
**Share one Google sign-in**, below the list on the Accounts page. Sign in to
Google once in any sign-in window; after that, **Continue with Google** in the
other windows doesn't ask for your Google password. YouTube keeps its own
Google sign-in.

The shared Google sign-in stays in the app, on this device. It is never stored
with your platform logins and never sent to VodLabs, and signing out of a
platform leaves it alone. **Sign out of Google**, or turning the setting off,
deletes it from the app.

While a [proxy](configuration.md#proxy) is on in Recorder, the sign-in window
and the background renewal of logins go through it on Windows, once Recorder
has been started with the proxy on. Right after you turn the proxy on or off,
they wait until you quit Recorder and open it again. On macOS and Linux the
window can't use the proxy yet: turn the proxy off to sign in, or paste
cookies (below), which needs no window.

## From the command line, or with cookies

If you can't use the sign-in window, you can give the recorder the cookies of
a browser that is signed in to the platform. In the app, use **Paste cookies**
on the Accounts page. With `vod`:

```sh
vod login tiktok                          # then paste a Cookie header
vod login youtube --cookies-file cookies.txt
vod login list
vod login remove tiktok
```

To copy a Cookie header, open the platform in your browser while signed in,
open the developer tools' **Network** tab, reload, select a request to the
platform's own site, and copy the value of its `Cookie` request header. A
`cookies.txt` file is the Netscape format that browser extensions for
exporting cookies produce.

A copied login signs the recorder in as you, and is as sensitive as your
password: don't share it or paste it anywhere else.
