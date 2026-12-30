# TrickCast

Shows a phone (Android or iPhone) or a Windows computer on other screens, and is a remote for TVs.

Download it from **https://trickcast.netlify.app**

Its owner can pause downloads or end TrickCast at trickcast.netlify.app/owner. The apps ask `/api/status` when they open (`Notice.kt`,
`updater/notice.go`, `App.swift`), and stop if it says `ended`. Without a connection the last answer stands.

| Screen | How | Delay |
| --- | --- | --- |
| Chromecast, Google TV, TVs with Chromecast built in | Mirror screen and sound; play videos, photos, songs and direct links | about half a second |
| Apple TV, Macs, TVs with AirPlay (many Samsung, LG, Roku, TCL and Hisense models) | Mirror screen and sound | about a quarter of a second |
| Anything with a web browser (Fire TV, consoles, laptops) | Open an address, type a code; picture only | under a second |
| Miracast TVs and dongles | Opens Android's own wireless display screen | set by Android |

**Mirror my screen** copies the phone; from Android 14 it can be one app instead of everything, for as long as that app is showing.
**Use as a second screen** gives the TV a browser of its own and leaves the phone free (`SecondScreen.kt`). It cannot be another
app: Android lets an app put only its own windows on a display it makes. Its sound also plays on the phone.

**Fill the TV**, a switch while mirroring from Android, cuts the sides of a phone that is wider than 16:9 (`SideTrimmer.kt`), so a
full-screen video fills the TV. An upright phone is not cut.

The delays are what the app asks each screen for, not measurements.

Apps that block screen capture (Netflix, Disney+, banking apps) show as black, and some
block sound. Android enforces that. Sound needs Android 10 or newer.

## iPhone and iPad

The same as on Android, except for what Apple rules out:

- The whole screen is shared, never one app, and iOS's own button starts it. A separate part of the app (`ios/Share`) then does the
  mirroring; iOS closes it if it uses over 50 MB. The two talk over loopback (`Wire.swift`), because the usual shared folder needs a
  permission that is lost when people sign the app themselves.
- Chromecasts are sent H.264, as iPhones cannot encode VP8. Old ones may stay black.
- **Second screen** works on AirPlay TVs only, through the phone's own Screen Mirroring, and only while TrickCast is in front.
- No Miracast, no infrared remote, and no installing of updates: it only says that one is out.

A simulated iPhone cannot broadcast, so `tools/iphone_test.py` feeds a made-up screen to the same code.

## TV remote

| TV | Pairing | What works |
| --- | --- | --- |
| Google TV, Android TV | a code on the TV | buttons, typing, swiping, apps, voice |
| Samsung from 2016 | Allow on the TV | buttons, typing, swiping, apps |
| LG with webOS | Accept on the TV | buttons, typing, a pointer, apps |
| Roku | none | buttons, typing, swiping, apps |
| Older TVs of 12 brands | none | buttons, from an Android phone with an infrared light |

It is in every app. All but the iPhone's can also share it with a browser on the same network.

A TV that is fully off can be turned on only if it listens for that on the network, often a setting on the TV.

## Updates

Every push to `main` publishes a build, with an `update-*.json` that describes it. TrickCast looks at that when it opens, and
from **Settings, Check for updates**, then installs the new build itself when told to. The iPhone app cannot: Apple does not allow it.

## How it is built

- `app/`: the Kotlin app. It finds screens, captures and encodes the phone's screen.
- `engine/cmd/trickcast-desktop/`: the Windows app, one .exe whose window is a page it serves to itself. It captures the
  main screen and the computer's sound (`engine/internal/desktop/`). No Miracast there: Windows has its own (Win+K).
- `ios/`: the iPhone app (`Sources`), its broadcast part (`Share`) and what both use (`Shared`), built by `tools/build_ios.sh`. `tools/build_mac.sh` makes the Mac app from `trickcast-desktop`.
- `website/`: the download page at trickcast.netlify.app. Its buttons point at the `latest` release, so new builds need no change there.
- `engine/`: the Go engine that talks to the TVs, built into `app/libs/engine.aar` by `tools/build_engine.sh`.
  - `trickcast/` is what the app calls.
  - `internal/gcast/` is Google Cast, `internal/browser/` the web page.
  - `internal/remote/` is the TV remote and its page, `tvremote/` what the phone apps call. `cmd/trickcast-remote` runs it
    alone, and `tools/test_tv.py` pretends to be the TVs.
  - `internal/airplay/` is [doubletake](https://github.com/omarroth/doubletake) (commit 3c76832) plus
    `external_source.go` and a sender name in `pairing.go`.

GitHub builds the APK and TrickCast.exe on every push, after mirroring an emulated phone and a Windows computer to a
simulated AirPlay TV.

## Licence and thanks

GPL-3.0-or-later (`LICENSE`), because doubletake carries GPL and LGPL terms (`engine/LICENSE`,
`engine/COPYING.GPL`). The Google Cast sender follows Chromium's
[Open Screen](https://github.com/chromium/openscreen) and what
[MirrorBridge](https://github.com/draczer01/mirrorbridge) (MIT) learned from real TVs. The TV remote follows
[androidtvremote2](https://github.com/tronikos/androidtvremote2) and [aiowebostv](https://github.com/home-assistant-libs/aiowebostv)
(both Apache-2.0), [samsung-tv-ws-api](https://github.com/xchwarze/samsung-tv-ws-api), and the infrared codes of
[Flipper-IRDB](https://github.com/Lucaslhm/Flipper-IRDB) (CC0). TrickCast.exe contains libvpx and Opus (both BSD).
