# Troubleshooting

When something goes wrong, start with the logs: **About → Open logs folder**
in the app, or the paths `vod info` prints. To report a bug, use **About →
Report a bug**, and paste in what **Copy diagnostics** puts on your clipboard
(versions, system, and the recorder's state; no logins).

## A stream went live but wasn't recorded

- **The app wasn't running**, or the computer was asleep. Nothing is recorded
  while the recorder is stopped. Turn on **Start at login** in
  **Settings → General** so a reboot doesn't stop it. While a recording runs,
  the recorder keeps a Mac or Windows PC from falling asleep on its own, but
  closing a laptop's lid still puts it to sleep.
- **The streamer's recording is disabled.** The Dashboard shows
  *Recording Disabled*, or *Live (recording disabled)*. Turn on its
  **Record** switch, or run `vod streamer enable`.
- **The stream needs an account.** The Dashboard shows *Sign-in required* or
  *Restricted*. [Sign in to the platform](platform-sign-in.md), if it is one
  that supports it.
- **The download folder is full or missing.** The Dashboard says so, and
  **Settings → Files** is marked.
- **The VodLabs service isn't watching the streamer.** The Dashboard shows
  *Not Watched*, and its tooltip says why: you track more streamers than the
  service checks for one recorder, or you've added as many new streamers as it
  takes in a day. The streamer stays in your list. Remove streamers you no
  longer need, or wait a day; it's picked up on its own once there is room.

`vod streamer check <url>` asks for a streamer's status right away.

## "Can't reach the VodLabs service"

The recorder learns that streamers are live from the VodLabs service. While it
can't reach it, recordings already running carry on, but nothing is checked
and no new recording starts. It keeps retrying on its own. If your own
connection works, the service may be having an outage; it recovers without you
doing anything.

## "This computer's clock is wrong"

The VodLabs service only accepts requests stamped close to its own time, so it
refuses every request from a computer whose clock is more than 30 seconds fast
or 5 minutes slow. Until the clock is fixed, no streamer can be added or
checked and no new recording starts. Signing in to a platform again or
restarting the app doesn't help.

Set the computer's date, time and time zone correctly. On Windows, open
**Settings → Time & language → Date & time** and turn on **Set time
automatically** and **Set time zone automatically**. On macOS, open **System
Settings → General → Date & Time** and turn on **Set time and date
automatically**. The warning clears within a minute.

## "This recorder can't read its saved identity"

The recorder identifies itself to the VodLabs service with a key it keeps in
your system keychain. A recorder that starts before the keychain is unlocked,
such as one started at boot on Linux, can't read that key. Until it can, no
streamer can be added or checked and no new recording starts. It doesn't
register as a new recorder instead, because that would lose the link to your
VodLabs account.

Unlock the keychain, which signing in to the desktop usually does. The recorder
tries again every two minutes or so.

If the keychain can't be unlocked any more, for example because the recorder now
runs on a server without a desktop, let it register again. It is then a new
recorder to the service, so sign in to your VodLabs account again if you use
one:

```sh
echo file > ~/.vodlabs-identity-store
```

If the message names `~/.vodlabs-creds.json` instead, the recorder isn't allowed
to read that file. Make the user it runs as the file's owner.

## "Update required"

The service has stopped serving this version. Open **Update**, or run
`vod update` if you use the command-line tool.

## The app won't update itself

The **Update** page says why the download or install failed. To get past it,
download the installer from the
[latest release](https://github.com/vodlabs-io/recorder/releases/latest) and
run it. It installs over the current version and keeps your settings and
recordings.

**Windows:** security software can block the updater. It runs a helper from
your temp folder and uses a scheduled task to replace the app once it quits.

## "This recorder could not reach" a platform

The status check ran on this machine and its request to the platform failed, with
the reason after the colon: `connection reset by peer` or a timeout usually means
a firewall, a proxy or a sandbox is blocking that platform. `vod doctor <platform>
<username>` runs the same check and shows what this machine can reach. Recording
needs that network path too, so the fix is on the network, not in the recorder.

## A platform works in the browser but not in the recorder

To send only Recorder through a SOCKS5 proxy, set it in **Settings › Network**
or with `vod proxy`; see [Proxy](configuration.md#proxy). That proxy takes
precedence over everything below.

If you reach the platform through a VPN or proxy app, the recorder uses the
proxy your system is set to, as browsers do: **Settings → Network & internet →
Proxy** on Windows, or **System Settings → Network → Details → Proxies** on
macOS. The daemon's log says *Using the system proxy* when it found one. Restart
the app after you change the proxy. A proxy auto-config (PAC) script is not
followed: set the proxy app's address and port instead, or turn on its TUN
mode, which covers every app.

To use another proxy, or none, set `HTTPS_PROXY` and `HTTP_PROXY` (such as
`http://127.0.0.1:7890`), or `NO_PROXY=*`, in the recorder's environment; the
system setting is then ignored. On Linux and in Docker, these variables are the
only proxy setting.

Platforms that stream over WebRTC send their video over UDP, which a proxy
does not carry. For those, use the VPN app's TUN mode.

In TUN mode, apps such as Clash, mihomo and sing-box usually answer every
site's name with a stand-in address from `198.18.0.0/15` (their *fake-IP*
mode) and carry it to the real site. Recorder 0.0.33 and earlier refused those
addresses, and `vod doctor` showed *address is not a public internet address:
198.18…* for every platform. Later versions reach a site through its stand-in
address, but still refuse a link that gives such an address itself.

## "Recorder's proxy isn't working"

While the [proxy](configuration.md#proxy) set in Recorder is on, Recorder
connects only through it, so when it fails, checks and recordings stop until
it works again. **Settings › Network** and `vod proxy test` say which step
failed:

- **Reaching the proxy**: the server's name or port is wrong, or the proxy
  isn't running. *Refused the connection* usually means the wrong port.
- **Talking to it as a SOCKS5 proxy**: the port belongs to something else,
  often an HTTP proxy. Recorder needs the SOCKS5 port; providers often list
  both.
- **Signing in**: the proxy wants a username and password, or turned away the
  ones saved. Type the password again and save.
- **Connecting through it**: the proxy reached its limit, or refuses the
  destination. Check your plan with the provider.
- **A secure connection through it**: something between Recorder and the
  internet is intercepting encrypted connections, which Recorder doesn't
  allow.
- **Reading the saved username and password**: the credential store is locked
  or refused access, as right after login on some Linux desktops. Recorder
  tries again on its own; unlock it, or save the password again.

Turn the proxy off (in the app, or `vod proxy off`) to go back to a direct
connection at once. The username and password stay saved.

**Sign-in windows don't open, or the app doesn't update itself, while the
proxy is on.** Those wait rather than connect directly. On Windows, sign-in
windows use the proxy once Recorder has been started with it on: if you
turned it on or off since, quit Recorder and open it again. On macOS and
Linux they can't use it yet; turn the proxy off to sign in to a platform.
Download app updates from [vodlabs.io](https://vodlabs.io).

**A recording fails with "streams over WebRTC".** That platform sends video
over UDP, which a SOCKS5 proxy can't carry. Turn the proxy off to record it.

## "The VodLabs service refuses this development build"

A build without a version number reports itself as `devel`, and the service only
serves those on the developers' own machines. A plain `go build`, a source archive
or a shallow clone all produce one. [Install a release](install.md#the-command-line-tool),
or run `./scripts/build.sh` from a full clone, which stamps the last release's
version.

## The app doesn't open

**Windows:** if SmartScreen shows "Windows protected your PC", click **More
info**, then **Run anyway**. Releases since 0.0.37 are signed by VODLABS LLC,
but SmartScreen can still warn about a release few people have run yet.

**Linux:** an error about `libwebkit2gtk-4.1.so.0` or the app indicator means
a library is missing:

```sh
sudo apt install libwebkit2gtk-4.1-0 libayatana-appindicator3-1
```

**macOS:** the app is signed and notarized. If macOS says it is damaged or
can't be checked, download it again from the
[releases page](https://github.com/vodlabs-io/recorder/releases/latest).

## The recorder won't start: port 4222 is in use

The recorder daemon listens on `127.0.0.1:4222`, on this machine only. If
another program already uses that port, often another NATS server, the daemon
can't start. Stop the other program. For the command-line tool alone, you can
instead move the daemon to another port with `daemon.port` in `config.toml`;
the desktop app always looks for it on 4222.

## Docker

[Running in Docker](docker.md#troubleshooting) covers a container that
keeps restarting, a Web UI that won't connect, and sign-in problems.

## A recording disappeared

Open **History** in the VOD Archive, or run `vod cleanup history -u
<username>`. It lists every recording the recorder deleted in the last 180
days, by cleanup or by hand, and why. A recording deleted outside the
recorder, for example in a file manager, is listed as "Removed outside the
recorder" once the recorder notices. A recording on a disk that is unplugged
is not gone: it comes back when the disk does.

## A folder shows as unavailable

A download, archive or scan folder the recorder can't reach, such as an
unplugged drive, a disconnected network share or a folder it isn't allowed to
open, shows as unavailable in **Settings › Files** and the VOD Archive.
Finished recordings wait to be moved there, and the recordings in it aren't
shared until it is back. After you fix it, select **Check
again** beside the folder, or **Check Folders Again** in the tray or menu bar
menu. The recorder looks at its folders again, retries the waiting moves and
lists the folder's recordings. It also checks on its own, but that can take a
while.

## Cleanup isn't freeing space

If deleting recordings doesn't free space on a disk, cleanup stops deleting
there and says so. Common causes: Time Machine local snapshots on a Mac (they
are released over time, or with `tmutil thinlocalsnapshots`), a recycle bin on
a network share (empty it, or turn it off for the recordings folder), and ZFS
or btrfs snapshots.

## Cleanup paused

Cleanup stops and asks before a run that would delete more than a quarter of
your recordings at once, and when its database of favorites and protection
was reset. Open **Settings › Cleanup** to see what it would delete, then
resume it or change the limits.

## A recording won't play, or plays sound without a picture

Some platforms send their best quality only in HEVC (H.265), a newer video
format, so a recording made at `best` can be HEVC. TikTok does this for most
LIVEs above 720p. The recorder saves the video as it arrives, without
re-encoding, so the file keeps that format.

- **Windows:** the built-in player needs Microsoft's
  [HEVC Video Extensions](https://apps.microsoft.com/detail/9NMZLZ57R3T7) from
  the Microsoft Store. Some PCs come with them. The app says so once when it
  sees a recording it can't play.
- **Any system:** [VLC](https://www.videolan.org/vlc/) plays HEVC as it is, as
  do Macs, iPhones, Android phones, and Chrome, Edge and Safari.
- **Files that play everywhere:** set the streamer's quality to `720p`. On
  TikTok that records H.264, at up to 720p.

## A recording has several files

A new file starts whenever the stream's video format changes, for example
when the streamer's encoder switches resolution, and at the size or length
limits set in [Configuration](configuration.md). Use **Merge parts…** in the
VOD Archive, or `vod merge <folder>`, to join them into one file.
