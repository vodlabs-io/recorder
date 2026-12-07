# What the recorder sends to VodLabs

This page says exactly what VodLabs Recorder and `vod` send to the VodLabs
service, and what stays on your computer, with links to the code that does
each part, so you can check it for yourself. It supplements the
[VodLabs privacy policy](https://vodlabs.io/privacy), which covers VodLabs
accounts, retention, your rights and everything else.

## The short version

- Recording happens on your computer. Video goes straight from the platform to
  your disk. VodLabs receives it only if you turn on [Sharing](#sharing) and
  someone downloads one of the VODs you share.
- Your platform logins stay on your computer, encrypted.
- The VodLabs service tells your recorder when the streamers you follow go
  live. To do that, it knows which streamers you follow.
- The service is free. In return, your recorder runs some live checks for
  other users, from your IP address.

## What stays on your device

- **Your recordings**, and the names and paths of your folders. If you turn on
  [Sharing](#sharing), your recorder describes the VODs it shares, and uploads
  the parts of one that someone downloads, but your folders stay on your
  computer.
- **Your platform logins.** They are encrypted with a key kept in your
  system's keychain (the macOS Keychain, Windows Credential Manager, or the
  Secret Service on Linux). On a system without a keychain, the key is derived
  from your machine's ID and your home folder, plus a value published in this
  code. That keeps the file from being read after it's copied to another
  machine, but it does not protect against someone who can run programs as
  you. ([internal/platformauth/store.go](../internal/platformauth/store.go))
- **Your favorites, what you protected from cleanup, and the cleanup
  history.**
- **Your settings, disk usage and logs.** The logs stay in your cache folder
  until you send them yourself, by email or with a
  [bug report](#error-reports-and-bug-reports).

## What the service receives from your recorder

| What | Why | Kept for |
| --- | --- | --- |
| A client ID: the public half of a key your recorder generates for itself. Unless you link the recorder to an account, it isn't linked to your name or email. | To tell recorders apart, and to verify that requests are really from yours. | Until your recorder has been out of touch for 90 days (a year, if it is linked to an account). |
| The streamers you follow, as platform and username, and any link you paste to add one. | To tell you when they go live, and to work out which streamer a link names. ([subscribe.go](../internal/cloud/subscribe.go), [status.go](../internal/cloud/status.go), [preflight.go](../internal/cloud/preflight.go)) | The same. |
| Your app version, operating system and CPU type, and whether the app or `vod` started the recorder. | To tell you about updates, and to stop serving versions that no longer work. ([heartbeat.go](../internal/cloud/heartbeat.go), [useragent.go](../internal/cloud/useragent.go)) | The same. |
| Your IP address. | To limit how much one address can use the free service, and for shared checks (below). | 30 days after your recorder was last connected. |
| That a recording of a streamer stalled. | So the service can check the stream again and give your recorder a fresh link. ([lag.go](../internal/cloud/lag.go)) | Not stored with your client. |

The service's logs, which can include IP addresses and streamer names, are
overwritten as they fill up. Encrypted backups of the service's database are
kept for up to three months. The service runs behind Cloudflare, which
handles the connection to it.

Whether a streamer is live, and their profile picture, are shared with
everyone who follows that streamer: that is public information on the
platform.

## Other connections the recorder makes

- **The platforms**, to record. On some platforms the recorder joins a
  broadcast as a guest viewer, from your IP address.
- **GitHub**, to download the recorder daemon and updates.
- **VodLabs' image server**, for streamers' profile pictures.
- **Sentry**, which VodLabs uses to collect error reports, only if you turn
  them on, and bug reports, only when you send one (below).

## Error reports and bug reports

**Error reports** are off until you turn them on. The app asks once, and you
can change your answer in Settings › General or with
`vod config error-reports on|off`. While they are on, the daemon, `vod` and
the app send a report to VodLabs' [Sentry](https://sentry.io) project when they
log an error or crash; a crash is sent the next time the program starts. A
report holds:

- what failed and where in the code, with the log lines just before it;
- the recorder's version, your operating system and CPU type, and what
  started the daemon;
- your IP address, which Sentry records from the connection;
- whatever the error names, such as a streamer or a folder.

The daemon and app remove before sending: your user name in folder paths,
your computer's name, email addresses, sign-in tokens, and the query part of
web addresses (where stream links keep their signatures). Your platform
logins are never in a report. Each place that logs an error sends at most one
report an hour. ([internal/errreport](../internal/errreport),
[desktop/src/bun/error-reports.ts](../desktop/src/bun/error-reports.ts),
[ui/mainview/lib/error-reports.ts](../ui/mainview/lib/error-reports.ts))

**Bug reports** are sent only when you send one, from the About screen or with
`vod report`, whether or not error reports are on. A bug report holds what you
write, your recorder's client ID (so it can be matched to the service's
records of your recorder), its version, your operating system and CPU type,
and your IP address. If you leave "Attach recent logs" ticked, or pass
`--logs`, it also holds the end of each log file, up to 1 MB each, with the
same things removed as above. Logs can name the streamers you follow, your
folders and the addresses the recorder connected to.
([internal/app/daemon/reports.go](../internal/app/daemon/reports.go))

Both kinds are kept for up to 90 days. Development builds send neither.

## Requests your recorder makes for the service

Some checks can only be done from your computer:

- **Stream links are tied to the address that asks for them.** A link the
  service fetched from its own address often would not play from yours. So
  when your recorder asks about a streamer, for example when you add one or a
  recording is about to start, the service usually has your recorder ask the
  platform directly.
- **Signed-in checks need your login**, which only your computer has.

For these, the service sends your recorder a request to make, and your
recorder sends back the result. The recorder enforces these rules itself, so
they hold whatever the service asks
([scrape_guard.go](../internal/cloud/scrape_guard.go),
[scraper.go](../internal/cloud/scraper.go)):

- **Only the platforms' own sites.** Each platform has a fixed list of hosts,
  built into the app. A request to any other host is refused, and so is a
  redirect that leads off the list.
- **Never your own network.** Addresses on your computer or local network
  (loopback, private, link-local and carrier-grade NAT ranges) are refused,
  including names that resolve to them, checked at the moment of connecting.
- **Only GET and POST requests**, at most 130 a minute, one at a time.
- **Only what the check needs comes back.** The reply carries just the
  response headers checks read, never `Set-Cookie`. For a signed-in check, the
  request must name the fields it needs, and your recorder extracts them
  before replying, so the rest of the page, including your own account
  details, stays on your computer.
- **Your login is attached only to its own platform.** The recorder adds your
  cookies only to requests for that platform's own domains. The service asks
  for a signed-in check only when your recorder asks about a streamer you
  follow, and sends the result only to you.

Stream links and headers from checks your recorder made are never shared with
other users.

## Shared checks: what the free plan asks in return

Knowing when thousands of streamers go live takes a great many requests to
the platforms. So that the free service stays affordable, your recorder also
runs some of these checks for streamers that other users follow. In practice:

- Platforms see those requests coming from your IP address, the same as the
  checks for your own streamers.
- The same rules apply to them as above: platform sites only, never your
  network, and a limit on how many.
- Your logins are never used for them.
- While your recorder is connected, the service keeps your IP address in the
  list of addresses it can run checks from, and removes it when you
  disconnect.

A paid plan will be able to turn shared checks off. The free service refuses
recorders that turn them off.

All live status checks, including the shared ones, are recorded in scraper.log.

## Linking your recorder to an account

Linking is optional, and needs a VodLabs account; the
[privacy policy](https://vodlabs.io/privacy#vodlabs-accounts) says what an
account keeps. You link to use [Sharing](#sharing). To link, your recorder
shows a code, and you confirm it on the dashboard while signed in. For the few
minutes the code is valid, the service holds it with your recorder's client
ID, computer name and app version, so the dashboard can show you which
recorder you are linking. Once linked, the service keeps:

- the link between your account and your recorder's client ID, with the
  computer name, so your account page can list your recorders;
- your account's email address, to show in the recorder which account it is
  linked to.

Linking gives the service no control over your recorder: nothing in the
recorder answers requests from the service. Your recorder remembers the link
in `account.json` in its settings folder. A recorder that was never linked
asks nothing about links when it starts.
([internal/account](../internal/account/link.go))

You can unlink at any time, from the recorder (Sign out in the account menu
at the bottom of the app's sidebar, or `vod cloud logout`) or from your
account page. Unlinking stops everything the recorder shared from being
listed.

## Sharing

Sharing is off until you turn it on (Settings › Sharing in the app, or
`vod share on`), and works only while your recorder is linked to an account. It is in a closed test. When it is on, your recorder
tells the service which of your VODs it can share, so they can be listed on
vod.garden. While Sharing is in its closed test, only VodLabs staff see the
listings. ([internal/sharing](../internal/sharing/service.go))

A VOD is shared only when it is ready, was recorded on a platform vod.garden
lists, was recorded signed out (or signed in on a platform where that only
adds quality), was not marked adult, and you haven't excluded it, its
streamer or its platform. Your recorder checks this itself and says nothing
about the VODs that don't qualify.
([eligibility.go](../internal/sharing/eligibility.go))

For each VOD it shares, your recorder sends:

- the streamer (platform, username and display name), the stream's title and
  category, and when it started and ended;
- whether it was recorded signed out or signed in, and whether the stream was
  marked adult;
- the video's resolution, frame rate, codecs and container;
- for each video file: its file name, size, start and end times, and SHA-256
  hash; and the hashes of each 4 or 8 MiB piece of it, with its BitTorrent v2
  root, so a copy can be checked against yours piece by piece;
- the VOD's poster (its thumbnail) and its storyboard (the small preview
  frames shown while scrubbing), with the times they show.

It also sends a hash of the whole list now and then, so the service can tell
when the two have drifted apart. ([wire.go](../internal/sharing/wire.go))

To hash your files, the recorder reads them in the background, at up to
50 MB/s by default (Settings › Sharing and `vod share status` show how far it
has got), and keeps the results in `share-index.json` and `share-pieces/` in
its settings folder.

### When someone downloads a VOD you share

Nobody connects to your computer. While Sharing is on, your recorder keeps its
connection to the service open, even when you follow no streamers, so it also
runs shared checks (above) for as long as it's connected. When someone
downloads a VOD you share, the service asks your recorder over that
connection for the pieces of it that VodLabs' download cache doesn't have yet,
and your recorder answers as each one is done. Your recorder checks each piece
against its hash and uploads it to the cache over HTTPS, the piece someone
waits on first, at up to 10 Mbit/s by default. On the default speed, the
pieces a viewer waits on after each of their first three seeks in a VOD's
player (on vod.garden, or in the app while it downloads) go up at up to
40 Mbit/s for a few seconds, and the service asks for no more than 32 MiB of
these a minute. Downloads never go faster, and a speed you choose holds for
every piece.
Settings › Sharing and `vod share status` show how much went up today, and
set the speed. The cache runs on Cloudflare. It keeps
a piece for 14 days at most, and gives it only to people the service lets
download that VOD. The service counts how many pieces and bytes your recorder
uploads each day, and keeps those counts for 90 days.
([upload.go](../internal/sharing/upload.go))

Your folder names and paths, your logs and your platform logins are never
sent, and your video only as described here.

Turning Sharing off, unlinking, or keeping your recorder out of touch for 30
days stops your VODs from being listed, and stops your recorder uploading.
Pieces already in the cache stay until they expire, so downloads already under
way can finish. The service keeps the VODs' descriptions, and the record that
your recorder held them, until you delete your account; after that, a VOD's
description is kept without any link to you.

## Downloading

Downloading is in the same closed test as Sharing, and works only while your
recorder is linked to an account. You paste a vod.garden link to a shared VOD
into Downloads in the app (or `vod download <link>`), and your recorder adds
it to its download queue, kept in `downloads.db` in its settings folder.
([internal/download](../internal/download/service.go))

To download, your recorder sends the service, signed with its key, the shared
VOD's ID from the link and which pieces of its files it still needs, and
whether the app's player just jumped to them. The
service answers with the VOD's description and short-lived permissions to
fetch those pieces from the download cache. The cache sees your IP address
and a permission that names your account and the file.

You can watch a download in the app while it downloads. Your recorder then
fetches the part being played first, and the rest in order from there; it
asks for nothing beyond what the download would fetch anyway.
([play.go](../internal/download/play.go))

Your recorder checks each piece against its hash as it arrives, then hashes
each whole file itself, so it never relies on the sharer's word for what it
got. It then puts the VOD in your VOD Archive. The VOD's `vod.json` notes that
it was downloaded, the shared VOD's ID, and when it arrived.
([job.go](../internal/download/job.go), [import.go](../internal/download/import.go))

While a download waits because nobody sharing it is online or the cache
doesn't have its pieces yet, your recorder keeps its connection to the
service open, like Sharing does, and so also runs shared checks while it
waits. The service uses that connection to say when pieces of a file the
download needs were cached or someone sharing it came online, naming only the
file's hash, and the download carries on at once.
([notice.go](../internal/download/notice.go))

The service limits how much each account and each IP address can download a
day. For that, it keeps how much your account and your IP address (for IPv6,
its /64) downloaded each day, and which pieces your account was given, so the
same piece isn't counted twice. It deletes these after two days.

A download waits rather than take a disk below the free space that
Cleanup (Settings › Cleanup) keeps, or take your recordings over its storage
limit, so it never makes Cleanup delete a recording to make room. Once it
has arrived, a downloaded VOD counts toward the storage limit like any other,
and Cleanup counts its age from when it arrived.

## Verify it yourself

- **Read and build the code.** Everything on this page
  is in its repository, and the [README](../README.md) shows how to build the
  app from source.
- **Check a download.** Every release file comes with a build provenance
  attestation, which proves it was built from this repository by its release
  workflow: `gh attestation verify <file> --repo vodlabs-io/recorder`.
- **Run the tests that guard each rule.**
  - Only platform sites, never your network:
    [scrape_guard_test.go](../internal/cloud/scrape_guard_test.go)
  - No `Set-Cookie`, only the headers checks read:
    [reply_headers_test.go](../internal/cloud/reply_headers_test.go)
  - Signed-in pages are reduced to the fields asked for:
    [browser_body_test.go](../internal/cloud/browser_body_test.go)
  - Logins are attached only when asked, and only to their platform's
    domains: [scraper_auth_test.go](../internal/cloud/scraper_auth_test.go),
    [platforms_login_test.go](../internal/vlconfig/platforms_login_test.go)
  - The request budget: [scraper_ratelimit_test.go](../internal/cloud/scraper_ratelimit_test.go)
  - Logins are encrypted on disk:
    [store_test.go](../internal/platformauth/store_test.go)
  - The client key is generated on your computer:
    [register_key_test.go](../internal/cloud/register_key_test.go)
  - Sharing sends nothing while it is off, and nothing about VODs that don't
    qualify, nor any folder or path:
    [service_test.go](../internal/sharing/service_test.go)
  - Uploads only the pieces asked for, and only after checking them:
    [upload_test.go](../internal/sharing/upload_test.go)
  - A download is checked piece by piece and file by file before it reaches
    your VOD Archive: [download_test.go](../internal/download/download_test.go)

## Deleting your data

When you stop using the recorder, the service deletes your client record, and
the streamer list that goes with it, once your recorder has been out of touch
for 90 days. IP addresses go after 30. A linked recorder is kept until you
unlink it, or a year after it was last in touch. For anything else, see
[Deleting your data](https://vodlabs.io/privacy#deleting-your-data) in the
privacy policy, or email dev@vodlabs.io.
