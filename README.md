<p align="center">
  <img src="docs/logo.svg" alt="TCI Announcer" width="96">
</p>

<h1 align="center">TCI Announcer</h1>

<p align="center">
  <b>Announces a TCI server by Bonjour,<br>
  so that programs which find TCI servers only by Bonjour, such as RadioMail 2, can list it.</b>
</p>

<p align="center">
  <a href="https://github.com/AC8L/TCIAnnouncer/actions/workflows/ci.yml"><img src="https://github.com/AC8L/TCIAnnouncer/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/AC8L/TCIAnnouncer/releases"><img src="https://img.shields.io/github/v/release/AC8L/TCIAnnouncer?label=release" alt="Latest release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="MIT License"></a>
  <img src="https://img.shields.io/badge/runs%20on-macOS%20%C2%B7%20iOS%20%C2%B7%20Windows%20%C2%B7%20Linux%20%C2%B7%20Raspberry%20Pi-555" alt="Runs on macOS, iOS, Windows, Linux and Raspberry Pi">
  <img src="https://img.shields.io/badge/Bonjour-__tci.__tcp-0f4a78" alt="Bonjour service type _tci._tcp">
</p>

<table align="center">
  <tr>
    <th>Settings page (Windows, Linux, Pi)</th>
    <th>Mac app</th>
    <th>iPhone and iPad</th>
  </tr>
  <tr valign="top">
    <td align="center"><a href="docs/screenshots/settings-page.png"><img src="docs/screenshots/settings-page.png" width="320" alt="The settings page of tci-announcer, headed TCI Announcer, announcing from a computer named Mac with the built-in mDNS responder. Under Announcements: Flex in the shack, 192.168.1.50:50001, switched on and announcing as tci-192-168-1-50.local:50001, and SunSDR on the Pi, shack-pi.local:40001, switched off; each has Edit and Delete. Under Add a TCI server, the line Found FLEX-6700 on this computer (TCI on port 40001), and the form filled in for it: the name FLEX-6700 on Mac, the host localhost and the port 40001, with the buttons Test and Announce"></a></td>
    <td align="center"><a href="docs/screenshots/mac-app.png"><img src="docs/screenshots/mac-app.png" width="260" alt="The Mac app's window, titled TCI Announcer, with a plus button in its title bar and the same two announcements: Flex in the shack, 192.168.1.50:50001, announcing as tci-192-168-1-50.local:50001, and SunSDR on the Pi, shack-pi.local:40001, off; each has an Edit button and a switch"></a></td>
    <td align="center"><a href="docs/screenshots/iphone-app.png"><img src="docs/screenshots/iphone-app.png" width="150" alt="The app on an iPhone, headed TCI Announcer, with a plus button and the same two announcements, each with a switch. Below them the switch Keep announcing in background, switched on, and the note that iOS stops announcing shortly after you leave the app, and that with the switch on the app stays awake by playing silence, which uses some battery"></a></td>
  </tr>
</table>

<p align="center">
  <sub>All three show the same test entries. On the settings page, SmartSDR for Mac was found on the same computer and the form was filled in for it.<br>
  The Mac window was not the active one, so its switches are grey. The iPhone picture is from the Simulator.</sub>
</p>

---

Some TCI servers, such as SmartSDR for Mac and SmartSDR for iOS, do not announce themselves by Bonjour. Some TCI programs, such as RadioMail 2, find servers only by Bonjour. TCI Announcer announces the server for them.

It only announces. It never carries TCI traffic: your program connects straight to the TCI server.

**Status:** new. RadioMail 2 and JS8Call-Mobile, both on a Mac, have connected to SmartSDR for Mac through an announcement from the Mac app. Those are the only tests with real TCI programs so far. See [What was tested](#what-was-tested).

## Which one do I run

| Your TCI server runs on | Run |
|---|---|
| Mac | the app (TCI Announcer) |
| iPhone or iPad | the app on the same device, or better an always-on Mac or Raspberry Pi that points at the iPad by its `.local` name |
| Windows | `tci-announcer.exe` |
| Raspberry Pi or Linux | `tci-announcer` |

The announcer does not have to run on the same machine as the TCI server. Both must be reachable on your local network.

TCI Announcer comes in two forms that do the same job:

- **The app** (TCI Announcer) is for the Mac, iPhone and iPad. It has its own window.
- **The program** (`tci-announcer`, on Windows `tci-announcer.exe`) is for Windows, Linux and the Raspberry Pi. It has no window of its own: you start it and keep it running, and its settings are a page in your web browser.

The program is also built for the Mac. The Releases page calls that one "the program without the app". Most Mac users want the app. See [Mac: the program without the app](#mac-the-program-without-the-app).

Download the Mac app, or the program for Windows, Linux and the Raspberry Pi, from the [Releases page](https://github.com/AC8L/TCIAnnouncer/releases/latest). Each download is an archive with one folder. The iPhone and iPad app is not there: you build it yourself with Xcode. Nothing is signed with a developer certificate.

## Quick start

### Mac

1. From the [Releases page](https://github.com/AC8L/TCIAnnouncer/releases/latest), download the `tci-announcer-app` zip. Unpack it and move **TCI Announcer** to your Applications folder.
2. Double-click it. The app is not signed with an Apple developer certificate, so macOS refuses the first time. Close the message, open System Settings, then Privacy & Security, scroll down and click **Open Anyway**. The author opened a downloaded copy this way.
3. If no window appears, click the menu bar icon, then **Open TCI Announcer**.
4. Start your TCI server, then switch to the app. It shows "Found ... on this device". Click **Announce it**, check the fields, and click **Announce**.

If you do not see "Found", click **+** and fill in the form yourself.

You do step 4 once. The app saves the announcement and announces it again every time it starts, before any window opens, with nothing to click. To have the app start by itself when you log in, turn on **Launch at Login** in the menu bar menu.

To build the app yourself instead, run `make apple-build` with Xcode installed. The app is then in `build/apple/Build/Products/Release`.

If another copy of the app has run on this Mac before (an earlier build, or a download after your own build), macOS may hold the new one when you open it from Finder: no window, and nothing is announced. Look for a system question and answer it. See [Mac: first start after a rebuild](#mac-first-start-after-a-rebuild).

Closing the window does not stop the app. It keeps announcing, with an icon in the menu bar. The menu there has **Open TCI Announcer**, **Launch at Login** and **Quit**. To delete an announcement, click **Edit**, then **Delete**, or right-click it.

### Mac: the program without the app

The Releases page also has `tci-announcer` for the Mac, in the `macos-arm64` (Apple silicon) and `macos-amd64` (Intel) archives. It is the same program as for Windows and Linux. It is not a part of the app, and the app does not need it. You need only one of the two.

Use it instead of the app if the Mac has no screen and you reach it by remote login, if you want to start the announcer from a script, or if you prefer a web page.

1. Download the archive for your Mac and unpack it.
2. In Terminal, go to the unpacked folder and run `./tci-announcer`. Keep that Terminal window open: the program announces only while it runs.
3. If the settings page does not open by itself, open `http://127.0.0.1:8737/`. Fill in [the form](#the-form) and click **Announce**.

macOS may refuse to start a downloaded copy, because the program is not signed with a developer certificate. If it does, run `xattr -d com.apple.quarantine tci-announcer` in the unpacked folder and start it again. This was not tried with a downloaded copy.

What is different from the app:

- No window, no menu bar icon and no **Launch at Login**.
- It keeps its own list of announcements, in its own [settings file](#options). It does not see the app's list, and the app does not see its list. Do not announce the same server from both.
- It announces with its built-in responder, not through the Mac's own Bonjour service as the app does. So it does not rename an announcement when another device already uses the name. See [Limits](#limits).
- It needs macOS 13 or newer, like the app.
- The RadioMail 2 and JS8Call-Mobile tests were made with the app. The program has not been tried with a real TCI program.

### iPhone and iPad

The Releases page has no iPhone or iPad app: Apple does not let an app be installed on a phone from a download like this. You build it on a Mac and put it on your own device. You need a Mac with Xcode, an Apple ID, a cable, and a device with iOS 16 or newer.

1. Get the source: on the [Releases page](https://github.com/AC8L/TCIAnnouncer/releases/latest), download **Source code (zip)** and unpack it.
2. Open `apple/TCIAnnouncer.xcodeproj` in Xcode.
3. In Xcode, open Settings, then Accounts, and sign in with your Apple ID.
4. Click **TCIAnnouncer** at the top of the list on the left, select the target **TCIAnnouncer**, and open Signing & Capabilities. Choose your own team. If Xcode says the bundle identifier is not available, change it to one of your own, for example with your call sign in it.
5. Connect the iPhone or iPad to the Mac with the cable and unlock it. Tap **Trust** if it asks about this computer.
6. On the device, open Settings, then Privacy & Security, then Developer Mode. Turn it on and restart when it asks. The switch appears only after the device has been connected to Xcode.
7. In Xcode, choose your device at the top of the window and press Run.
8. If iOS refuses to open the app because the developer is not trusted, open Settings on the device, then General, then VPN & Device Management. Tap your Apple ID there and trust it. Then open the app again.
9. Allow local network access when iOS asks. Then tap **Announce it**, or **+** to add a server. To delete an announcement, tap it and then **Delete**, or swipe it.

With a free Apple ID, the app stops opening after 7 days. Press Run in Xcode again to renew it. With a paid Apple developer account it lasts a year.

Steps 3 to 8 and the 7 days were not tried: the app has only run in the Simulator, never on a real device. They are Apple's usual steps for putting your own app on a device.

If TCI Announcer and the program that needs it are on the same device, turn on **Keep announcing in background**. See [iPhone and iPad limits](#iphone-and-ipad-limits).

### Windows

1. From the [Releases page](https://github.com/AC8L/TCIAnnouncer/releases/latest), download the `windows-amd64` zip (most PCs) or the `windows-arm64` zip (ARM PCs). Unpack it.
2. Run `tci-announcer.exe` and keep its window open. The program is not signed, so Windows may warn that the publisher is unknown. Allow it through the firewall (UDP 5353).
3. The settings page opens at `http://127.0.0.1:8737/`. Fill in the form and click **Announce**.

On Windows, only the automatic tests have run (on GitHub). Nobody has started the program on a real PC yet. Please report what you see.

### Raspberry Pi and Linux

1. From the [Releases page](https://github.com/AC8L/TCIAnnouncer/releases/latest), download the archive for your machine: `linux-armv6` (any Raspberry Pi), `linux-arm64` (64-bit ARM) or `linux-amd64` (PC). Unpack it with `tar xzf` and the file's name.
2. In the unpacked folder, run `./tci-announcer`. On a desktop the settings page opens by itself. If not, open `http://127.0.0.1:8737/`.
3. Fill in the form and click **Announce**.

For a Pi with no screen, see [Raspberry Pi as a service](#raspberry-pi-as-a-service).

### The form

| Field | What to type |
|---|---|
| Name | what your TCI program will list, for example `Flex on my-mac` |
| Host | empty or `localhost` for a server on this computer; otherwise its IP address (`192.168.1.50`) or name (`my-ipad.local`) |
| Port | the TCI port, often 40001 or 50001 |

Type only the host in Host: no `ws://`, and no port.

**Test** connects to the server and tells you whether it speaks TCI.

**Prefilled:** the program looks for a TCI server on this computer, on ports 40001, 50001, 40002 and 50002. If it finds one, the form is filled in for you. The web page looks only when the page loads. The app looks when it starts and when you switch back to it, and shows "Found" only while the list is empty. If you started your TCI program later, reload the page, or switch back to the app. Nothing is announced until you click **Announce**. If it says the server only listens on the loopback address, turn on network connections in your TCI program.

Looking and testing only open a connection and close it. They send no TCI command, so they do not change your radio.

**Saved:** your announcements are saved. The app and the program announce them again every time they start, with nothing to click. To stop announcing one without deleting it, switch it off.

The announcer does not watch the TCI server. If you close the server, the announcement stays: your TCI program still lists the name, but cannot connect.

## A server on another machine

Type that machine's name or IP address in Host.

A server on another machine is announced only on the network interface (for example Wi-Fi or Ethernet) that reaches it. A server on this machine is announced on all of them. (With Avahi, Avahi decides.)

A `.local` name is usually better than an IP address. Your router may give the machine a new address later. The name stays the same.

Example: SmartSDR for iOS runs on an iPad, and a Mac or Pi stays on all day. On the Mac or Pi, add:

- Name: `Flex on my-ipad`
- Host: `my-ipad.local` (use your iPad's own name)
- Port: `40001`

On Linux and the Pi, **Test** cannot look up `.local` names. With Avahi running, the announcement still works; test with the IP address if you want to check. See [Limits](#limits).

## Raspberry Pi as a service

This runs the announcer at every boot. These commands have **not** been run on a real Pi. The unit file passed `systemd-analyze verify` in a Debian container and was never started under systemd.

Download the `linux-armv6` archive from the [Releases page](https://github.com/AC8L/TCIAnnouncer/releases/latest). It holds the program and the unit file. Copy it to the Pi:

```sh
scp tci-announcer-*-linux-armv6.tar.gz USER@PI-NAME.local:
```

On the Pi:

```sh
tar xzf tci-announcer-*-linux-armv6.tar.gz
cd tci-announcer-*-linux-armv6
sudo install -m 755 tci-announcer /usr/local/bin/tci-announcer
sudo cp tci-announcer.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now tci-announcer
```

Then open `http://PI-NAME.local:8737/` from another computer.

The page answers only to the Pi's IP address and its own names (`PI-NAME`, `PI-NAME.local`). Another name, such as `PI-NAME.lan` from your router, is refused unless it is the Pi's full host name or the host you gave to `--listen`.

**Warning:** this page has no login. `--listen` on the network, which this service uses, lets anyone on your network change what is announced, and make the program try to connect to any host and port (the **Test** button). Web pages on other sites are refused. Do not do this on a network you do not trust, and never forward the port from the internet.

## Check that it works

On a Mac:

```sh
dns-sd -B _tci._tcp
```

It lists the announced names. Press Ctrl+C to stop it.

On Linux (package `avahi-utils`):

```sh
avahi-browse -rt _tci._tcp
```

Then open RadioMail 2 or JS8Call-Mobile and look for the name. This last step has been tried with RadioMail 2 and with JS8Call-Mobile, both on a Mac. JS8Call-Mobile also lets you type the server's address and port by hand.

## Limits

- At most 16 announcements. A name is 1 to 63 bytes (63 plain letters) and cannot end with a dot, and two of your announcements cannot share one. Ports are 1 to 65535.
- **`tci-announcer` on Windows, macOS, and Linux without Avahi (built-in responder):** if another device already uses the same name, it is not renamed. Give each announcement its own name. The Mac app and Avahi do rename (`Name (2)` or `Name #2`).
- **Built-in responder:** it announces helper names, such as `tci-192-168-1-50.local` for another machine and `tci-my-mac.local` for this one. It does not answer a direct address question for them; it sends the address along with the service answer. Apple's resolver handled this. Other programs may not.
- **Built-in responder, same computer names:** two computers with the same host name, both without Avahi, would use the same helper name. Give the computers different names.
- **Built-in responder, IPv6 only:** on a network with only IPv6, a server on this computer is not announced.
- **Built-in responder on Windows:** a server on this computer is announced with every IPv4 address of the PC, those of virtual adapters included. A program may try one that does not work. (This has never been run on Windows.)
- **VPN:** a server reached only through a VPN is announced on all interfaces. A TCI program on the same computer as the announcer may then fail to connect to it.
- **Linux without Avahi:** a `.local` name in Host does not work. Use an IP address, or install and run Avahi (`avahi-daemon`).
- **Windows:** the firewall must allow the program to use UDP port 5353, in and out.
- **Web page:** no login. It listens on this computer only unless you change `--listen`. On the network, anyone there can change announcements and make the program test any host and port. Keep it on this computer unless you trust the network.
- **Mac app:** see the next section.
- **iPhone and iPad:** see below.

### Mac: first start after a rebuild

macOS may hold a newly built copy of the app at start until you answer a system question about the app's data from the earlier build. Until then there is no window and nothing is announced.

What was seen: with data from an earlier build on the Mac, a new copy opened the Finder way showed no window and announced nothing, every time. We did not read the question itself. The same copy started from Terminal worked:

```sh
"build/apple/Build/Products/Release/TCI Announcer.app/Contents/MacOS/TCI Announcer"
```

So did a copy with a different bundle identifier, which has no earlier data, and an older build that had run before. All these builds were "Sign to Run Locally". Signing with your own team (Signing & Capabilities in Xcode) should avoid the problem. That was not tried.

### iPhone and iPad limits

- iOS stops the announcement shortly after you leave the app. It comes back when you return.
- **Keep announcing in background** (off by default) keeps the app awake by playing silence. It does not interrupt other audio. It uses battery. The App Store does not accept apps that do this. It has never been checked on a real device.
- iOS asks for permission to use the local network. Without it, the app cannot reach other devices.

## How it works

Each announcement is an ordinary Bonjour (mDNS / DNS-SD) service of type `_tci._tcp` in `local`: a name, a port and the host to connect to. There are no TXT keys.

| Host you type | What is announced |
|---|---|
| empty or `localhost` | this machine: its own `.local` name (app and Avahi), or the helper name `tci-<computer>.local` (built-in responder). Announced on all interfaces |
| this computer's own IP address | the same as `localhost` |
| another IP address | a helper name, `tci-<address>.local`, that points at the address |
| a host name | that name (app and Avahi). A name with no dot gets `.local` |

For a server on another machine, the app and the built-in responder announce on one interface only: the one that reaches the server. Both use all interfaces when they cannot tell which one that is, for example when the route goes through a VPN. They check again every 60 seconds. When a host name cannot be looked up, they differ: the built-in responder announces nothing until it can. The app announces on all interfaces if the name has never been found, and otherwise keeps the interface it had. Avahi publishes on the interfaces it serves.

The Mac and iOS app uses the system's Bonjour. `tci-announcer` has two ways, called backends:

- **Avahi**, on Linux when `avahi-daemon` is running.
- **Built-in** responder, on Windows, macOS, and Linux without Avahi.

The built-in responder cannot point an announcement at another machine's name. So for a host name it looks up the IP address itself and announces that, under a helper name. It looks again every 60 seconds and follows a change. If it cannot look the name up, it announces nothing, the entry shows an error, and it keeps trying.

On Windows, the firewall may ask whether to allow the program. It needs UDP port 5353, which mDNS uses.

The exact rules are in [the design document](docs/superpowers/specs/2026-12-31-tci-announcer-design.md).

## Options

```
tci-announcer [--listen 127.0.0.1:8737] [--config FILE] [--backend auto|avahi|builtin] [--no-browser] [--version]
```

| Flag | Meaning |
|---|---|
| `--listen` | address of the settings page. `0.0.0.0:8737` opens it to the network, without a password: anyone there can change announcements and test any host and port |
| `--config` | settings file |
| `--backend` | how to announce: `auto`, `avahi` or `builtin` |
| `--no-browser` | do not open the settings page |
| `--version` | print the version and stop |

Settings file, unless you give `--config`:

| System | File |
|---|---|
| Windows | `%AppData%\tci-announcer\config.json` |
| Linux | `~/.config/tci-announcer/config.json` |
| macOS | `~/Library/Application Support/tci-announcer/config.json` |
| Pi service above | `/var/lib/tci-announcer/config.json` |

## Building from source

You need this only for the iPhone and iPad app, or to change the program or the app. The programs on the Releases page are the ones `make dist` builds. The Mac app there is the macOS build of `make apple-build`, made for both Apple silicon and Intel.

You need Go 1.27.4 or newer. For the app you need Xcode (tested with 27.3).

| Command | Result |
|---|---|
| `make build` | `tci-announcer` for this machine |
| `make dist` | programs for Windows, Linux (including Pi) and macOS in `dist/` |
| `make test` | Go tests |
| `make apple-test` | tests of the app's logic |
| `make apple-build` | Release build of the app for macOS and the iOS Simulator |
| `make clean` | removes the build results |

For a real iPhone or iPad, open `apple/TCIAnnouncer.xcodeproj` and set your own team. You may also need your own bundle identifier.

## What was tested

"Mac" is one Apple silicon Mac. Bonjour was checked with `dns-sd`, `avahi-browse`, `avahi-resolve` and a small test client of our own. Only the RadioMail 2 and JS8Call-Mobile rows are tests with a real TCI program.

The one-interface rule was added late. The rows for the iOS app, the first row for the Mac app and the Linux run of the Go tests are from before it. The rows for the iOS app, the first row for the Mac app and the "opened the Finder way" row are from before the **Delete** button in the edit window. The Release builds and the "Mac app serving a client" row were run on the final code.

| What | How | Result |
|---|---|---|
| Go program: rules, settings, probe, web page and API | `make test` on macOS; the same tests on Linux (arm64 container) | passed |
| App logic | `make apple-test`; also with the real Bonjour tests switched on | passed (100 tests; without the switch, 19 are skipped; with it, one, which needs a network without an IPv6 route) |
| Cross-builds | `make dist` | seven programs built |
| Finding and testing a TCI server | SmartSDR for Mac on the same machine, Go and Swift code | found, `FLEX-6700` |
| Built-in responder | `dns-sd -B`, `-L`, `-G` on the Mac | listed, resolved, withdrawn on stop. Also names with dots, spaces, brackets and accents, such as `TCI at 192.0.2.30` |
| A client on the same Mac, server on the Mac | test client: browses `_tci._tcp`, connects by service name with Apple's Network framework, as an iOS or Mac TCI program may, and reads SmartSDR's greeting. Against `tci-announcer` (built-in responder): a `localhost` entry and an entry for the Mac's own address | connected, got the greeting |
| A client on the same Mac, target on another machine | the same test client, plain TCP connect to the router, announced by `tci-announcer` | connected through the LAN interface (before the one-interface rule it hung) |
| The same, with the app's Bonjour code | the app's publishing code run from a test program, not the app itself | connected through the LAN interface |
| Built-in responder on Linux with two networks | containers, a server on the same machine | each network was given only its own address |
| Avahi backend | `scripts/test-avahi-docker.sh`: real `avahi-daemon` in a Debian arm64 container, including daemon restart and host rename | passed |
| Web page | Chromium, desktop and narrow screen, keyboard only | worked |
| Mac app | started with a test entry; `dns-sd -B`, `-L` | listed, resolved, gone after quit |
| Mac app serving a client on the same Mac | the built Release app, started from Terminal. A local entry and an entry for the Mac's own address; an entry for the router | the first two got SmartSDR's greeting. The third connected through the LAN interface and was listed on that interface only. Nothing was listed after quit |
| RadioMail 2 on the same Mac | by hand, by the author: the Mac app announced SmartSDR for Mac (port 40001), and RadioMail 2 made an ARDOP connection on 40 m through that server. Afterwards the Mac's system log was read | worked, as the author reports. The log shows RadioMail browsing `_tci._tcp` and, within two seconds, connecting to the announced host name and port: two short connections, then three longer ones, the longest about three minutes. The log does not show what was sent |
| JS8Call-Mobile on the same Mac | by hand, by the author: the Mac app from release 0.1.0 announced SmartSDR for Mac with a FlexRadio (port 40001), and JS8Call-Mobile was used with that server. Afterwards the Mac's system log was read | worked, as the author reports. The log shows JS8Call-Mobile browsing `_tci._tcp` for 16 seconds and, one second later, connecting by host name to port 40001 for 27 seconds. An earlier connection of 5 seconds went to an IP address and came before the browsing, so it did not come from the announcement. The log does not show what was sent |
| Mac app opened the Finder way | the same build with a fresh bundle identifier | showed its window and announced |
| iOS app, announcing | iPhone Simulator, started with a test entry; `dns-sd -B`, `-L` | listed, resolved |
| iOS app, screens | a separate UI test in the Simulator: add, test, edit, off and on, delete (Bonjour not checked after each step) | worked |
| Release builds of the app | `make apple-build` | macOS and iOS Simulator built |
| Unit file for the Pi | `systemd-analyze verify` in Debian | no errors |
| Automatic checks on GitHub (CI) | the Go tests on Linux, Windows and macOS, `make dist`, the Avahi script, `make apple-test` and both app builds. The real Bonjour tests are switched off there, except in the Avahi script | passed |
| Downloads of release 0.1.0 | downloaded from the Releases page and compared with `SHA256SUMS`. Before upload: the Apple silicon Mac program asked for its version; the three Linux programs started in Debian containers (the `armv6` one in an ARMv7 container) | checksums matched; version 0.1.0; each Linux program printed its settings page address. The page was not opened there |
| Mac app in release 0.1.0 | the zip unpacked again on the Mac; `codesign --verify`, `spctl --assess`. The app was not started | version 0.1.0, for Apple silicon and Intel; the "Sign to Run Locally" signature is valid; macOS's check of downloaded apps rejects it, so the first start needs **Open Anyway** |
| Mac app from release 0.1.0 after a download | by hand, by the author: downloaded with Safari, moved to Applications, opened with **Open Anyway**. Checked afterwards: the program file inside is identical to the one in the zip, it still carries the download mark, the app was running, and `dns-sd -B` listed its announcement | opened, ran and announced. It is the copy JS8Call-Mobile connected through |

### Not tested

- The program started on Windows, including the one-interface choice there. Only the Go tests ran on Windows (on GitHub), without the real Bonjour tests.
- The Windows programs and the Intel Mac program from the release: they were built and never run. A Mac program opened after a download: macOS may block it, because it is not signed.
- A real Raspberry Pi. The Avahi path ran in a Debian arm64 container. The 32-bit ARM program was only started, in a container.
- A real iPhone or iPad (Simulator only), and an iPad layout.
- The iOS local network permission question, and keeping announcements alive in the background.
- The Mac app's window operated by hand (add, edit, switch, delete). The **Delete** button in the edit window, on any system: it was only built.
- The Mac app opened from Finder with its normal identifier after a rebuild, past the point where macOS holds it: no window appeared. See [Mac: first start after a rebuild](#mac-first-start-after-a-rebuild).
- The settings page opened from another device. The rules for that were tested on one computer.
- Launch at Login and the Mac menu bar item, by hand.
- A real change of network (Wi-Fi to Ethernet) while announcing.
- RadioMail 2 or JS8Call-Mobile on an iPhone or iPad, either of them with the `tci-announcer` program as the announcer, and either of them with the TCI server on another machine. Both tests were on a single Mac, with the Mac app.
- Announcing a TCI server that runs on a second real machine.
- The program opening your browser by itself.
- A real restart of the Mac's Bonjour service (`mDNSResponder`).
- A name collision between two different machines.
- The web page in Safari or on a phone.
- The systemd service actually running.

## Licence

MIT. See [LICENSE](LICENSE).
