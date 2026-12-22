# Command-line reference

`vod` controls the recorder daemon, `vlrecd`, which does the recording. If no
daemon is running, `vod` starts one. The desktop app talks to the same daemon,
so changes made with `vod` show up in the app and the other way round.

Every command takes `--help`. Most listing commands take `--json` for output
you can script against. To run `vod` without a person watching, see
[Using the recorder from an AI agent or a script](agents.md).

```text
vod [--config <file>] <command> [options]
```

`--config`, or `-c`, points at a config file other than the
[default one](configuration.md).

## Recording

| Command | What it does |
| --- | --- |
| `vod record <url>`<br>`vod record <platform> <username>` | Track a streamer, record them whenever they are live, and follow their status. Aliases: `rec`, `r`. |
| `vod record --once <url>` | Record one broadcast, then stop tracking the streamer. |
| `vod record --once --wait 30m --duration 1h --json <url>` | The same, unattended: wait up to 30 minutes for the stream, stop after an hour, and print one JSON result. Exits with 0 if it recorded, 2 if the stream never went live, 1 otherwise, including when this machine cannot reach the platform. See [the result](agents.md#the-result). |
| `vod record --variant 720p <url>` | Record at a given quality instead of the default. |
| `vod status` | Show what is being recorded, with live statistics. `--json` prints it once as JSON. |
| `vod status filter -p <platform> [-u <username>]` | The same, for one platform or streamer. |

`vod`, `vod status` and `vod record` keep a live view open in a terminal. When
stdout is not a terminal they print the current state once and exit, and
`vod record --once` runs unattended, as if given `--json` without the JSON.

## Streamers

| Command | What it does |
| --- | --- |
| `vod streamer add <url>`<br>`vod streamer add <platform> <username>` | Track a streamer without following its status. Takes `--variant`. Alias: `str`. |
| `vod streamer list` | List tracked streamers, their status, settings and tags. `-p <platform>`, `--tag` and `--untagged` filter. |
| `vod streamer remove <url>` | Stop tracking a streamer. Alias: `rm`. |
| `vod streamer disable <url>` | Stop recording a streamer, but keep watching whether they are live. |
| `vod streamer enable <url>` | Record a disabled streamer again. |
| `vod streamer check <url>` | Check a streamer's status now and print it, or why the check failed. With a platform login stored, the check runs in the background instead. |
| `vod streamer variant <url> [variant]` | Set a streamer's quality, or clear it when no variant is given. |
| `vod streamer tag <url> <tag>…`<br>`vod streamer untag <url> <tag>…` | Add tags to a streamer, creating any that don't exist yet, or take tags off. |
| `vod streamer config path`<br>`vod streamer config edit` | Print or edit the streamers file. |

Every command that takes `<url>` also accepts `<platform> <username>`.

## Tags

Tags group streamers under names of your own, such as a game or a community.
A recording has the tags of its streamer.

| Command | What it does |
| --- | --- |
| `vod tags` | List tags and how many streamers have each. Takes `--json`. |
| `vod tags rename <tag> <new name>` | Rename a tag. Renaming it to another tag's name merges the two, after asking; `--yes` merges without asking. |
| `vod tags color <tag> <color>` | Set a tag's color: `gray`, `blue`, `cyan`, `teal`, `green`, `indigo`, `violet` or `pink`. |
| `vod tags delete <tag>` | Delete a tag, after asking; `--yes` doesn't ask. Its streamers and their recordings stay. Alias: `rm`. |

`vod streamer list` and `vod vods list` take `--tag <tag>`, or `-t`, to show
only streamers or recordings with that tag. Repeat it to show those with any
of several tags. `--untagged` shows the ones without tags, and with `--tag` it
adds them to what `--tag` shows. Tag names match whole, ignoring case.

## Recordings

| Command | What it does |
| --- | --- |
| `vod vods list` | List recordings, newest first. Filter with `-p <platform>` and `-u <username>`; `-n` sets how many (50 by default); `--rescan` re-reads the folders first; `--paths` prints only folder paths; `--favorites`, `--protected`, `--deleting-soon`, `--tag` and `--untagged` narrow it further. Alias: `recordings`. |
| `vod vods favorite <folder>…`<br>`vod vods unfavorite <folder>…` | Add recordings to your favorites, or remove them. |
| `vod vods protect <folder>…`<br>`vod vods protect --streamer <platform> <username>`<br>`vod vods protect --platform <platform>` | Protect recordings from cleanup: one by one, every recording of a streamer, or every recording on a platform, including future ones. `vod vods unprotect` takes the same arguments and removes only that protection. |
| `vod merge <folder>` | Join a recording's files into one `vod.mp4`, or `vod.webm` when WebM parts can be joined without re-encoding. It is queued; `--keep-parts` keeps the originals as `.bak` files. |
| `vod queue list` | List merge jobs. |
| `vod queue cancel <job_id>`<br>`vod queue retry <job_id>`<br>`vod queue rm <job_id>` | Cancel, retry, or remove a job. |
| `vod queue pause`<br>`vod queue resume` | Pause the queue after the running job, or resume it. |
| `vod flv-fix <file.ts>…` | Repair raw FLV captures into clean files that convert to MP4 without re-encoding. `-o` names the output; `-v` logs each repair. |

## Cleanup

See [Automatic cleanup](configuration.md#automatic-cleanup).

| Command | What it does |
| --- | --- |
| `vod cleanup` | Show the cleanup policy, how many recordings there are and how many are protected, free space, and the last and next cleanup. `--json`. |
| `vod cleanup preview` | Show what the policy would delete now. `--max-age`, `--max-storage` and `--min-free` preview a different one; `--list` lists each recording. |
| `vod cleanup set --max-age 30d --max-storage 500GiB --min-free 50GiB` | Change the limits; `off` clears one. `--keep-favorites on\|off`. When the change deletes recordings now, it shows them and asks; `--yes` confirms without asking. |
| `vod cleanup on`<br>`vod cleanup off` | Turn cleanup on or off. Turning it on asks the same way. |
| `vod cleanup run` | Clean up now; asks first. `--dry-run` only shows what it would delete. |
| `vod cleanup resume` | Resume cleanup after it paused to ask. |
| `vod cleanup history` | List deleted recordings and why. `-p`, `-u` and `-n` filter; `--json`. |

## Platforms and sign-in

| Command | What it does |
| --- | --- |
| `vod platforms` | List the platforms the recorder supports. |
| `vod login <platform>` | Store a platform login from a pasted Cookie header, or from `--cookies-file cookies.txt`. See [Signing in to platforms](platform-sign-in.md). |
| `vod login list` | List stored logins and say where their key is kept, or why they can't be read. |
| `vod login remove <platform>` | Delete a stored login. |
| `vod cloud` | Show how often the VodLabs service is checking each platform. |

## Sharing (closed test)

These commands are left out of `vod --help` while [Sharing](data.md#sharing)
is in its closed test.

| Command | What it does |
| --- | --- |
| `vod cloud login` | Link this recorder to your VodLabs account: opens a page where you confirm the code it shows. |
| `vod cloud logout` | Unlink it. Anything it shared stops being listed. |
| `vod cloud status` | Show which account the recorder is linked to. `--json`. |
| `vod share status` | Show whether Sharing is on, what is shared, what is being prepared and why the rest isn't shared. `--vods` lists every VOD; `--json`. |
| `vod share on`<br>`vod share off` | Turn Sharing on or off. On shares every VOD that qualifies, the archive included; off stops all of them being listed. |
| `vod share exclude platform <platform>`<br>`vod share exclude streamer <platform> <username>`<br>`vod share exclude vod <folder or session id>` | Keep a platform, a streamer or one VOD from being shared. `vod share include` takes the same arguments and removes only that exclusion. |

## Settings and the daemon

| Command | What it does |
| --- | --- |
| `vod config path`<br>`vod config edit` | Print or edit the config file. Alias: `cfg`. |
| `vod config error-reports [on\|off]` | Show, or turn on or off, sending error reports to VodLabs. See [error reports](data.md#error-reports-and-bug-reports). |
| `vod config login-key [auto\|file]` | Show, or choose, where the key that encrypts your platform logins is kept. `file` keeps logins through a new machine ID, for [servers without a keychain](platform-sign-in.md#on-a-server-without-a-keychain), but anyone with a copy of the settings folder can then use them. |
| `vod report [--logs] <what went wrong>` | Send a bug report to VodLabs. `--logs` attaches the end of each log file. Prints a report ID to quote in a GitHub issue. |
| `vod proxy [status]`<br>`vod proxy set [<link>]`<br>`vod proxy on\|off\|test\|forget` | Show or change the SOCKS5 [proxy](configuration.md#proxy) Recorder connects through. `set` takes a link such as `socks5://username@host:port`, or `--host`, `--port` and `--username`, which change only what they name; it asks for the password, or reads it with `--password-stdin`, then tests the proxy. `off` keeps the setting, `forget` deletes the saved username and password. `--json` for `status`. |
| `vod info` | Print the daemon's settings and the paths of its files and logs. |
| `vod health` | Exit with 0 if the daemon is running and answering, 1 if not. Never starts a daemon. For scripts and container health checks. |
| `vod doctor [<url> \| <platform> [<username>]]` | Check that this machine can record: the daemon, its connection to the VodLabs service, and whether this machine reaches the service and GitHub. Given a platform, also whether the service offers it and this machine reaches its site; given a streamer this recorder tracks, it runs a real status check. `--json` for scripts. Exits 1 if any check fails. Never starts a daemon. |
| `vod web url`<br>`vod web token [--rotate]` | Print a sign-in link for the [Web UI](docker.md#signing-in), or its token. `--rotate` replaces the token and signs every browser out. |
| `vod update` | Update the daemon and `vod` to the latest release. A `vod` installed by a package manager (Homebrew, Scoop, winget, Chocolatey, a system package) is left to it, and `vod update` names the command. |
| `vod restart` | Restart the daemon. |
| `vod quit` | Stop all recordings and the daemon. Finished recordings are processed first unless you pass `--force`. |
