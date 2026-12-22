# Configuration

Most settings are in the desktop app under **Settings**. They are saved to a
config file you can also edit by hand, and the command-line tool uses the same
files.

## Where everything is stored

| | macOS | Linux | Windows |
| --- | --- | --- | --- |
| Settings, streamers, logins | `~/Library/Application Support/vodlabs/recorder/` | `~/.config/vodlabs/recorder/` | `%AppData%\vodlabs\recorder\` |
| Logs and downloaded daemons | `~/Library/Caches/vodlabs/recorder/` | `~/.cache/vodlabs/recorder/` | `%LocalAppData%\vodlabs\recorder\` |
| Recordings | `~/Downloads` unless you choose another folder | the same | the same |

The settings folder holds:

- `config.toml`, the settings;
- `streamers.toml`, the streamers you track and their options;
- `processing.db`, the queue of recordings waiting to be processed or merged;
- `vods.db`, your favorites, what you protected from cleanup, and the cleanup
  history;
- `cookies.json`, your platform logins, encrypted, and in some cases
  `cookies.key`, [the key to them](platform-sign-in.md#on-a-server-without-a-keychain).

In Docker, these are the `/config`, `/cache` and `/recordings` volumes; see
[Running in Docker](docker.md#folders).

`vod info`, and **About** in the app, print the exact paths on your machine.
To keep everything somewhere else, set `VLREC_CONFIG_DIR` and
`VLREC_CACHE_DIR` to the folders to use.

The recorder's identity with the VodLabs service, a key it generated for
itself, is kept in your system keychain, or in `~/.vodlabs-creds.json` where
there is no keychain. `~/.vodlabs-identity-store` records which, so that a
recorder started while the keychain is locked
[waits for it](troubleshooting.md#this-recorder-cant-read-its-saved-identity).
Also kept in the keychain is the username and password of a
[proxy](#proxy) you set, which has no fallback file.

## config.toml

The file is created on first run, with a comment above every setting. Open it
with `vod config edit`. The main settings:

| Setting | Default | What it does |
| --- | --- | --- |
| `session.download_dir` | your Downloads folder | Where recordings are written while they are captured. A local disk works best. |
| `session.output_template` | `{platform}/{username}/{datetime}` | The folder layout for each recording, inside the download folder. It can't be a full path such as `D:\Recordings\{username}`: Settings won't save one, and recordings use the default layout instead. Other placeholders include `{date}`, `{time}`, `{year}` and `{timestamp}`. Every recording gets a folder of its own: a layout that can't tell two recordings apart, such as `{platform}/{username}`, gets the start `{datetime}` added to its last folder's name, such as `alice_2026-11-30_20-15-00-0800`. |
| `session.variant` | `best` | The quality to record: `best`, `worst`, or a named one such as `720p`. Where a platform sends its best quality only in HEVC, `best` records HEVC; see [A recording won't play](troubleshooting.md#a-recording-wont-play-or-plays-sound-without-a-picture). |
| `session.split_size`<br>`session.split_duration` | off | Start a new file at a size (`"2GB"`) or a length (`"1h30m"`). |
| `session.sanitize_flv` | `true` | Repair unstable FLV streams while recording. |
| `session.resume_window` | `15m` | When a recording stops while the stream is still live (an update, a restart or crash, or switching Record off), continue it in the same VOD if recording restarts within this long. `"off"` finishes it at once. |
| `session.keep_awake` | `true` | On macOS and Windows, keep the computer from falling asleep on its own while a recording runs. A sleeping computer misses the stream until it wakes. Closing a laptop's lid still puts it to sleep. |
| `processing.archive_dir` | off | Move each finished recording to this folder, for example an external drive. |
| `processing.scan_dirs` | none | Extra folders, such as an old drive, to list in the VOD Archive. They are only read. |
| `processing.delete_part_files` | `true` | Delete a recording's parts once they are turned into the finished video. |
| `processing.encoder` | `auto` | The video encoder for merges: `auto` picks a working hardware encoder, `software` uses x264. |
| `processing.low_space_warn_gb` | `20` | Warn when a recording folder has less free space than this, in GiB. |
| `retention.enabled` | `false` | Delete old recordings automatically, by the three limits below. See [Automatic cleanup](#automatic-cleanup). |
| `retention.max_age` | off | Delete recordings older than this, such as `"30d"` or `"2w"`. |
| `retention.max_storage` | off | Keep the recordings in the download and archive folders under this size, such as `"500GiB"`, deleting the oldest first. |
| `retention.min_free_space` | off | Keep at least this much free on each disk that holds the download folder or an archive folder, such as `"50GiB"`, deleting the oldest recordings on that disk first. |
| `retention.keep_favorites` | `true` | Never delete favorites. |
| `retention.notify` | `true` | Show a notification when cleanup deletes recordings (desktop app). |
| `logins.key` | `auto` | Where the key that encrypts your platform logins is kept. `auto` uses the system keychain or, where there is none, a key made from this machine's ID and your home folder. `file` uses `cookies.key` in the settings folder, so logins survive a new machine ID, but anyone with a copy of that folder can use them. `vod config login-key` changes it without a restart. See [On a server without a keychain](platform-sign-in.md#on-a-server-without-a-keychain). |
| `logger.level` | `info` | How much to log: `debug`, `info`, `warn` or `error`. |
| `error_reports.enabled` | not set (off) | Send error reports to VodLabs. The app asks once; change it in Settings › General or with `vod config error-reports on\|off`. See [What the recorder sends](data.md#error-reports-and-bug-reports). |

Environment variables override the file, for the daemon and for `vod` alike:
`VLREC_DOWNLOAD_DIR`, `VLREC_ARCHIVE_DIR`, `VLREC_OUTPUT_TEMPLATE`,
`VLREC_VARIANT`, `VLREC_SPLIT_SIZE`, `VLREC_SPLIT_DURATION`,
`VLREC_DELETE_PART_FILES`, `VLREC_ENCODER`, `VLREC_LOG_LEVEL`,
`VLREC_LOG_MODE`, `VLREC_DAEMON_HOST` and `VLREC_DAEMON_PORT`. The Web UI's
settings, under `[web]`, are described in [Running in Docker](docker.md#settings).

## Proxy

Recorder can send its connections through a SOCKS5 proxy, without changing
anything else on your computer: your browser and other apps keep their own
connection. Set it in the app under **Settings › Network**, or with
[`vod proxy`](cli.md#settings-and-the-daemon):

```sh
vod proxy set socks5://alice@proxy.example.com:1080   # asks for the password
vod proxy test
vod proxy off
```

The Server field and `vod proxy set` take a whole link, such as
`socks5://username:password@host:port`, `username:password@host:port` or the
`host:port:username:password` form many proxy providers list. A proxy without
a username and password works too.

While the proxy is on:

- **Everything Recorder connects to goes through it**: the VodLabs service,
  status checks, recordings, the daemon's own updates and the app's downloads.
  Host names are looked up by the proxy, not on your computer. Connections to
  this computer, such as the app talking to the daemon, stay direct.
- **Recorder never connects directly instead.** If the proxy is down or turns
  the login away, checks and recordings stop, the app shows a banner, and
  nothing reaches the internet until the proxy works again or you turn it off.
  Turning it on or off takes effect at once: connections already open are
  closed and reopened through the new route, so a recording keeps going in
  the same VOD after a short gap.
- **The app's windows take the proxy when Recorder starts.** On Windows,
  platform sign-in windows, the page checks some platforms need, the
  automatic renewal of platform logins and streamers' pictures go through it
  once Recorder has been started with the proxy on. Turning the proxy on or
  off, or a move of the relay to another port, closes them until you quit
  Recorder and open it again. On macOS and Linux they can't use the proxy yet
  and wait until it is off, and pictures show initials.
- **Updates to the app itself wait until it is off** (the Update page says so;
  download new versions from [vodlabs.io](https://vodlabs.io) meanwhile).
- **Platforms that stream over WebRTC can't be recorded**, because their video
  travels over UDP, which a SOCKS5 proxy doesn't carry. The recording fails
  with a reason that says so. Their live checks still work.
- **Checks your recorder runs for other users go through it too**, since they
  are Recorder's connections.

The username and password are kept in your system's credential store (the
macOS Keychain, Windows Credential Manager, or the Secret Service on Linux),
never in `config.toml`, and are sent only to your proxy. The app and the
daemon's local API can save a password but never read it back. **Turn off**
keeps them; **Forget username and password** deletes them. `config.toml`
holds the rest, under `[proxy]`: `enabled`, `host`, `port`, and
`relay_port`, the port on `127.0.0.1` through which the app's own downloads
and windows reach the proxy. A program can use that port only with a key
that only your user can read or, on Windows and Linux, by running as your
user.

A proxy that changes its exit address between connections can break
platforms that tie a stream link to the address that asked for it. Pick a
fixed ("sticky") address if your provider offers one.

In Docker, and for a proxy with a username and password where there is no
credential store (a Linux server without one), the setting can't be saved.
Set `HTTPS_PROXY=socks5://user:password@host:port` in the recorder's
environment instead; see
[A platform works in the browser but not in the recorder](troubleshooting.md#a-platform-works-in-the-browser-but-not-in-the-recorder).
The proxy set in Recorder takes precedence over `HTTPS_PROXY` and the system
proxy.

## streamers.toml

The app and `vod streamer` keep this file up to date, and it is safe to edit.
Streamers are listed by platform, or by URL:

```toml
[streamers]
twitch = ["example"]
urls = ["https://www.tiktok.com/@example/live"]
```

Rules give some streamers their own options:

```toml
[[rules]]
twitch = ["example"]
variant = "720p"
split_duration = "2h"
```

A rule can set `variant`, `output_template`, `split_size`, `split_duration`,
`archive_dir` and `delete_part_files`, plus:

- `record = false`, to keep watching whether a streamer is live but record
  nothing;
- `monitor = false`, to record the next broadcast only, then remove the rule.

Use `"off"` for `split_size`, `split_duration` or `archive_dir` to turn that
setting off for those streamers only.

Tags group streamers under names of your own, such as a game or a community:

```toml
[[tags]]
name = "Valorant"
color = "blue"
twitch = ["example"]
kick = ["example2"]
```

A tag's name can be up to 40 characters, without commas, and two names that
differ only in case are the same tag. `color` is optional: `blue`, `cyan`,
`teal`, `green`, `indigo`, `violet` or `pink`, or gray when it's left out.
Listing a streamer under a tag doesn't add it to `[streamers]`, and a streamer
you remove keeps its tags, so they come back if you add it again. A recording
has the tags of its streamer. `vod streamer tag` and `vod tags` edit tags for
you; see the [command-line reference](cli.md#tags).

## Automatic cleanup

Cleanup deletes old recordings so the disk doesn't fill. It is off until you
turn it on in **Settings › Cleanup**, or with `vod cleanup set` and `vod
cleanup on`. Before it deletes anything, the app shows what it would delete
and asks.

Any limit that is passed deletes recordings, oldest first:

- **Maximum age** deletes every recording older than it.
- **Storage limit** keeps the recordings in the download and archive folders,
  together with what is recording now, under a size.
- **Free space** keeps a minimum free on each disk that holds the download
  folder or an archive folder, deleting the oldest recordings on that disk.

Cleanup deletes whole recording folders, including anything you put in them.
It never deletes:

- recordings in scan folders, which it doesn't count either;
- protected recordings: one you protected, or every recording of a streamer
  or a platform you protected, and favorites while "Never delete favorites" is
  on;
- recordings still being processed, moved or merged, or one that is playing;
- a recording made in the last 24 hours, for the storage limit and free space;
- a recording the recorder first saw in the last 24 hours, such as one you
  copied in or one in an archive folder you just added, unless you confirmed it.

It runs every hour, soon after a disk drops under the free space you set, and
after new recordings push the archive over the storage limit. **Deleting
soon** in the VOD Archive lists what it will delete within a week, and when.
Every recording it deletes, or that you delete, is listed in the cleanup
history for 180 days, with the reason.

Cleanup stops and asks before a run that would delete more than a quarter of
your recordings, for example after the clock jumps or a hand edit to
`config.toml`. It also stops deleting for free space on a disk where deleting
recordings doesn't free space, which happens with Time Machine local snapshots
or a network share with a recycle bin.

If two recorders share an archive folder, only the one that cleans it up first
does so; the other leaves that folder alone. Protect recordings on the
recorder that cleans it.

Your favorites and protection are kept in `vods.db` and follow a recording
when it is moved or merged. A recording without a `vod.json` is known by its
folder, so renaming that folder by hand loses its favorite and protection.
