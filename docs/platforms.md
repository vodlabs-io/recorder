# Supported platforms

The recorder records live broadcasts from these platforms. **Sign-in** marks
the ones where [signing in](platform-sign-in.md) lets you record streams that
need an account. **Required** marks a platform that shows nothing without an
account: the recorder can follow streamers there only while you are signed in.
Each name links to that platform's page, with the links it accepts, what can't be
recorded and the file you get.

| Platform | Sign-in |
| --- | --- |
| [17LIVE](https://vodlabs.io/platforms/17live/) | |
| [AsianCamModels](https://vodlabs.io/platforms/asiancammodels/) | |
| [Bigo](https://vodlabs.io/platforms/bigo/) | Yes |
| [Bilibili](https://vodlabs.io/platforms/bilibili/) | Yes |
| [BongaCams](https://vodlabs.io/platforms/bongacams/) | |
| [BuzzCast](https://vodlabs.io/platforms/buzzcast/) | |
| [CAM4](https://vodlabs.io/platforms/cam4/) | |
| [CameraPrive](https://vodlabs.io/platforms/cameraprive/) | Yes |
| [CamSoda](https://vodlabs.io/platforms/camsoda/) | |
| [Cams.com](https://vodlabs.io/platforms/cams/) | |
| [Chaturbate](https://vodlabs.io/platforms/chaturbate/) | Yes |
| [CHZZK](https://vodlabs.io/platforms/chzzk/) | Yes |
| [Douyin](https://vodlabs.io/platforms/douyin/) | |
| [Douyu](https://vodlabs.io/platforms/douyu/) | |
| [Dreamcam](https://vodlabs.io/platforms/dreamcam/) | |
| [ePlay](https://vodlabs.io/platforms/eplay/) | |
| [Fansly](https://vodlabs.io/platforms/fansly/) | Yes |
| [FC2 Live](https://vodlabs.io/platforms/fc2live/) | Yes |
| [Flirt4Free](https://vodlabs.io/platforms/flirt4free/) | |
| [Huya](https://vodlabs.io/platforms/huya/) | |
| [ImLive](https://vodlabs.io/platforms/imlive/) | |
| [Instagram](https://vodlabs.io/platforms/instagram/) | Required |
| [Kick](https://vodlabs.io/platforms/kick/) | |
| [Kwai](https://vodlabs.io/platforms/kwai/) | |
| [LiveJasmin](https://vodlabs.io/platforms/livejasmin/) | |
| [LiveMe](https://vodlabs.io/platforms/liveme/) | |
| [ManyVids](https://vodlabs.io/platforms/manyvids/) | |
| [MICO](https://vodlabs.io/platforms/mico/) | |
| [Mixch](https://vodlabs.io/platforms/mixch/) | |
| [MyFreeCams](https://vodlabs.io/platforms/myfreecams/) | |
| [Niconico](https://vodlabs.io/platforms/niconico/) | |
| [Nimo TV](https://vodlabs.io/platforms/nimotv/) | |
| [PandaLive](https://vodlabs.io/platforms/pandalive/) | |
| [Peeks](https://vodlabs.io/platforms/peeks/) | |
| [PopkonTV](https://vodlabs.io/platforms/popkontv/) | |
| [RPLAY](https://vodlabs.io/platforms/rplay/) | |
| [Rumble](https://vodlabs.io/platforms/rumble/) | |
| [RUTUBE](https://vodlabs.io/platforms/rutube/) | |
| [Sexchat](https://vodlabs.io/platforms/sexchat/) | |
| [SOOP](https://vodlabs.io/platforms/soop/) | Yes |
| [Streamate](https://vodlabs.io/platforms/streamate/) | |
| [Stripchat](https://vodlabs.io/platforms/stripchat/) | Yes |
| [Superlive](https://vodlabs.io/platforms/superlive/) | |
| [SWAG](https://vodlabs.io/platforms/swag/) | Yes |
| [Tango](https://vodlabs.io/platforms/tango/) | |
| [TiLive](https://vodlabs.io/platforms/tilive/) | Yes |
| [TikTok](https://vodlabs.io/platforms/tiktok/) | Yes |
| [TwitCasting](https://vodlabs.io/platforms/twitcasting/) | |
| [Twitch](https://vodlabs.io/platforms/twitch/) | Yes |
| [VK Video Live](https://vodlabs.io/platforms/vklive/) | |
| [X](https://vodlabs.io/platforms/x/) | Yes |
| [XCams](https://vodlabs.io/platforms/xcams/) | |
| Xiaohongshu | |
| [XLoveCam](https://vodlabs.io/platforms/xlovecam/) | |
| [YouNow](https://vodlabs.io/platforms/younow/) | Yes |
| [YouTube](https://vodlabs.io/platforms/youtube/) | Yes |

On Bigo, the recorder sees when a streamer goes live without an account, but
Bigo shows the stream itself only to signed-in viewers. To record Bigo streams,
[sign in](platform-sign-in.md) to Bigo with a spare account, not the one you
watch with. The app asks you to confirm this before it opens Bigo's sign-in page.

Bigo's website stops showing any stream to an account that has looked up too
many rooms, so the recorder looks a room up with your account only when a
recording needs it: once to start each broadcast, and again when the recording
needs a fresh stream. It makes at most 24 such lookups a day. When they are used
up, broadcasts that start later that day wait until lookups free up again.

If Bigo's website stops showing your account rooms anyway, the Accounts page
shows **Account refused**, and the recorder makes no more lookups with it.
Signing in again with the same account doesn't help: sign in with a different
Bigo account. Bigo's app may still work for the refused account.

On RPLAY, some streams can only be recorded by the desktop app: for those, the
app opens RPLAY's own page in a small window for a few seconds, so the site's
browser check passes, and asks for the stream from there. Without the desktop
app running (the `vod` command line on its own, or the Docker image), the
recorder still records RPLAY's other streams. Streams that RPLAY shows only to
signed-in viewers can't be recorded.

`vod platforms` lists the platforms your installed version supports. A newly
added platform can need an app update before it appears.

A few platforms, such as AsianCamModels, ManyVids, XCams and YouNow, send some
or all of their streams over WebRTC, which travels over UDP. Those can't be
recorded while a [proxy](configuration.md#proxy) is on in Recorder: the
recording fails and says why.

A page from a site not listed here can still be recorded once, while it is
live: use **Record once** in the app, or `vod record --once <url>`.

## Sites that run on a supported platform

Many sites are white labels: they show another platform's streamers under their
own name. You can paste a link from any site below as usual. The recorder
records the stream from the platform in the right-hand column and lists it under
that platform.

| Site | Platform |
| --- | --- |
| Asians Live | AsianCamModels |
| Buzzu, ELive, Galla | TiLive |
| CamDolls, Camster, FILF, KinkLive, Naked, PrivateLive | Flirt4Free |
| CameraBoys, DatingCam.org, FetishFix, JOYourself, LivePrivates, LiveSex, LiveSexAsian, MaturesCam, MyCams, MyTrannyCams, XXXCams | LiveJasmin |
| CamModels, CamsFreeFun, Chatmate, GayFreeFun, HomeCams, Jerkmate, JizzRouletteLive, LiveFreeFun, LiveHDCams, LoveSexxxy, MileHighCams, MyCamDirect, NextDoorChat, NuruLive, Pornication, PrivateFeeds, RealLiveGuys, Streamen, TSMate, VividCams, XFameLive | Streamate |
| EuroGirlsWebcam, WebXCams | XCams |
| EuroLive, RoyalCams | BongaCams |
| FireCams | Cams.com |
| Hi Live | LiveMe |
| SexLikeReal (VR cam girls) | Dreamcam |
| Supermen, TGirlsCams | ImLive |
| Sweepsex | Chaturbate |
| XHamsterLive, XTease | Stripchat |

