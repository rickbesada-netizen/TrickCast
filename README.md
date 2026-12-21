# TrickCast

Shows an Android phone or a Windows computer on other screens.

| Screen | How | Delay |
| --- | --- | --- |
| Chromecast, Google TV, TVs with Chromecast built in | Mirror screen and sound; play videos, photos, songs and direct links | about half a second |
| Apple TV, Macs, TVs with AirPlay (many Samsung, LG, Roku, TCL and Hisense models) | Mirror screen and sound | about a quarter of a second |
| Anything with a web browser (Fire TV, consoles, laptops) | Open an address, type a code; picture only | under a second |
| Miracast TVs and dongles | Opens Android's own wireless display screen | set by Android |

The delays are what the app asks each screen for, not measurements.

Apps that block screen capture (Netflix, Disney+, banking apps) show as black, and some
block sound. Android enforces that. Sound needs Android 10 or newer.

## How it is built

- `app/`: the Kotlin app. It finds screens, captures and encodes the phone's screen.
- `engine/cmd/trickcast-desktop/`: the Windows app, one .exe whose window is a page it serves to itself. It captures the
  main screen and the computer's sound (`engine/internal/desktop/`). No Miracast there: Windows has its own (Win+K).
- `engine/`: the Go engine that talks to the TVs, built into `app/libs/engine.aar` by `tools/build_engine.sh`.
  - `trickcast/` is what the app calls.
  - `internal/gcast/` is Google Cast, `internal/browser/` the web page.
  - `internal/airplay/` is [doubletake](https://github.com/omarroth/doubletake) (commit 3c76832) plus
    `external_source.go` and a sender name in `pairing.go`.

GitHub builds the APK and TrickCast.exe on every push, after mirroring an emulated phone and a Windows computer to a
simulated AirPlay TV.

## Licence and thanks

GPL-3.0-or-later (`LICENSE`), because doubletake carries GPL and LGPL terms (`engine/LICENSE`,
`engine/COPYING.GPL`). The Google Cast sender follows Chromium's
[Open Screen](https://github.com/chromium/openscreen) and what
[MirrorBridge](https://github.com/draczer01/mirrorbridge) (MIT) learned from real TVs. TrickCast.exe contains libvpx and Opus (both BSD).
