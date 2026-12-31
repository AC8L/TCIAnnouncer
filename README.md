# TCI Announcer

Some TCI servers, such as SmartSDR for Mac and SmartSDR for iOS, do not announce themselves by Bonjour. Some TCI programs, such as RadioMail 2, find servers only by Bonjour. TCI Announcer announces the server for them.

It only announces. It never carries TCI traffic: your program connects straight to the TCI server.

**Status:** new. RadioMail 2 has not yet been seen listing an announcement from it. See [What was tested](#what-was-tested).

## Which one do I run

| Your TCI server runs on | Run |
|---|---|
| Mac | the app (TCI Announcer) |
| iPhone or iPad | the app on the same device, or better an always-on Mac or Raspberry Pi that points at the iPad by its `.local` name |
| Windows | `tci-announcer.exe` |
| Raspberry Pi or Linux | `tci-announcer` |

The announcer does not have to run on the same machine as the TCI server. Both must be reachable on your local network.

There are no ready-made downloads and no signed release yet. You build it yourself from this source.

## Quick start

### Mac

1. With Xcode installed, run `make apple-build` in this folder.
2. In Finder, open `build/apple/Build/Products/Release` and double-click **TCI Announcer**. If no window appears, click the menu bar icon, then **Open TCI Announcer**.
3. Start your TCI server, then switch to the app. It shows "Found ... on this device". Click **Announce it**, check the fields, and click **Announce**.

If you do not see "Found", click **+** and fill in the form yourself.

Closing the window does not stop the app. It keeps announcing, with an icon in the menu bar. The menu there has **Open TCI Announcer**, **Launch at Login** and **Quit**. To delete an announcement, right-click it or swipe it.

### iPhone and iPad

1. Open `apple/TCIAnnouncer.xcodeproj` in Xcode.
2. Under Signing & Capabilities, choose your own team. You may also need to change the bundle identifier to one of your own. Then select your device and press Run. (This has only been run in the Simulator, never on a real device.)
3. Allow local network access when iOS asks. Then tap **Announce it**, or **+** to add a server.

If TCI Announcer and the program that needs it are on the same device, turn on **Keep announcing in background**. See [iPhone and iPad limits](#iphone-and-ipad-limits).

### Windows

1. On a Mac or Linux machine with Go, run `make dist`. Copy `dist/tci-announcer-windows-amd64.exe` (or `-arm64.exe`) to the PC.
2. Run it and keep its window open. Allow it through the firewall (UDP 5353).
3. The settings page opens at `http://127.0.0.1:8737/`. Fill in the form and click **Announce**.

Nothing has been run on Windows yet. Please report what you see.

### Raspberry Pi and Linux

1. Run `make dist`. Use `tci-announcer-linux-armv6` (any Raspberry Pi), `-arm64` (64-bit ARM) or `-amd64` (PC).
2. Run the program. On a desktop the settings page opens by itself. If not, open `http://127.0.0.1:8737/`.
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

On the machine where you ran `make dist`:

```sh
scp dist/tci-announcer-linux-armv6 packaging/linux/tci-announcer.service USER@PI-NAME.local:
```

On the Pi:

```sh
sudo install -m 755 tci-announcer-linux-armv6 /usr/local/bin/tci-announcer
sudo cp tci-announcer.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now tci-announcer
```

Then open `http://PI-NAME.local:8737/` from another computer.

**Warning:** this page has no login. The service opens it to your network, so anyone on your network can change what is announced. Do not do this on a network you do not trust, and never forward the port from the internet.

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

Then open RadioMail 2 or JS8Call-Mobile and look for the name. This last step has not been tried yet. JS8Call-Mobile also lets you type the server's address and port by hand.

## Limits

- At most 16 announcements. A name is 1 to 63 bytes (63 plain letters), and two of your announcements cannot share one. Ports are 1 to 65535.
- **`tci-announcer` on Windows, macOS, and Linux without Avahi (built-in responder):** if another device already uses the same name, it is not renamed. Give each announcement its own name. The Mac app and Avahi do rename (`Name (2)` or `Name #2`).
- **Built-in responder:** it announces helper names, such as `tci-192-168-1-50.local` for another machine and `tci-my-mac.local` for this one. It does not answer a direct address question for them; it sends the address along with the service answer. Apple's resolver handled this. Other programs may not.
- **Built-in responder, same computer names:** two computers with the same host name, both without Avahi, would use the same helper name. Give the computers different names.
- **Built-in responder, IPv6 only:** on a network with only IPv6, a server on this computer is not announced.
- **VPN:** a server reached only through a VPN is announced on all interfaces. A TCI program on the same computer as the announcer may then fail to connect to it.
- **Linux without Avahi:** a `.local` name in Host does not work. Use an IP address, or install and run Avahi (`avahi-daemon`).
- **Windows:** the firewall must allow the program to use UDP port 5353, in and out.
- **Web page:** no login. It listens on this computer only unless you change `--listen`. Keep it that way unless you trust the network.
- **iPhone and iPad:** see below.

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

For a server on another machine, the app and the built-in responder announce on one interface only: the one that reaches the server. They fall back to all interfaces when they cannot tell, for example when the name cannot be looked up or the route goes through a VPN. They check again every 60 seconds. Avahi publishes on the interfaces it serves.

The Mac and iOS app uses the system's Bonjour. `tci-announcer` has two ways, called backends:

- **Avahi**, on Linux when `avahi-daemon` is running.
- **Built-in** responder, on Windows, macOS, and Linux without Avahi.

The built-in responder cannot point an announcement at another machine's name. So for a host name it looks up the IP address itself and announces that, under a helper name. It looks again every 60 seconds and follows a change. If it cannot look the name up, the entry shows an error and it keeps trying.

On Windows, the firewall may ask whether to allow the program. It needs UDP port 5353, which mDNS uses.

The exact rules are in [the design document](docs/superpowers/specs/2026-12-31-tci-announcer-design.md).

## Options

```
tci-announcer [--listen 127.0.0.1:8737] [--config FILE] [--backend auto|avahi|builtin] [--no-browser] [--version]
```

| Flag | Meaning |
|---|---|
| `--listen` | address of the settings page. `0.0.0.0:8737` opens it to the network, without a password |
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

"Mac" is one Apple silicon Mac. Bonjour was checked with `dns-sd`, `avahi-browse`, `avahi-resolve` and a small test client of our own, not with a real TCI program.

The one-interface rule was added late. The rows for the Mac app, the iOS app, the Release builds and the Linux run of the Go tests are from before it.

| What | How | Result |
|---|---|---|
| Go program: rules, settings, probe, web page and API | `make test` on macOS; the same tests on Linux (arm64 container) | passed |
| App logic | `make apple-test`; also with the real Bonjour tests switched on | passed (85 tests; without the switch, 17 are skipped) |
| Cross-builds | `make dist` | seven programs built |
| Finding and testing a TCI server | SmartSDR for Mac on the same machine, Go and Swift code | found, `FLEX-6700` |
| Built-in responder | `dns-sd -B`, `-L`, `-G` on the Mac | listed, resolved, withdrawn on stop |
| A client on the same Mac, server on the Mac | test client: browses `_tci._tcp`, connects by service name with Apple's Network framework, as an iOS or Mac TCI program does, and reads SmartSDR's greeting. Against `tci-announcer` (built-in responder): a `localhost` entry and an entry for the Mac's own address | connected, got the greeting |
| A client on the same Mac, target on another machine | the same test client, plain TCP connect to the router, announced by `tci-announcer` | connected through the LAN interface (before the one-interface rule it hung) |
| The same, with the app's Bonjour code | the app's publishing code run from a test program, not the app itself | connected through the LAN interface |
| Built-in responder on Linux with two networks | containers, a server on the same machine | each network was given only its own address |
| Avahi backend | `scripts/test-avahi-docker.sh`: real `avahi-daemon` in a Debian arm64 container, including daemon restart and host rename | passed |
| Web page | Chromium, desktop and narrow screen, keyboard only | worked |
| Mac app | started with a test entry; `dns-sd -B`, `-L` | listed, resolved, gone after quit |
| iOS app, announcing | iPhone Simulator, started with a test entry; `dns-sd -B`, `-L` | listed, resolved |
| iOS app, screens | a separate UI test in the Simulator: add, test, edit, off and on, delete (Bonjour not checked after each step) | worked |
| Release builds of the app | `make apple-build` | macOS and iOS Simulator built |
| Unit file for the Pi | `systemd-analyze verify` in Debian | no errors |

### Not tested

- Any run on Windows, including the one-interface choice there. The programs are only cross-built.
- A real Raspberry Pi, or 32-bit ARM. The Avahi path ran in a Debian arm64 container.
- A real iPhone or iPad (Simulator only), and an iPad layout.
- The iOS local network permission question, and keeping announcements alive in the background.
- The Mac app's window operated by hand (add, edit, switch, delete).
- The Release build opened from Finder.
- The built Mac app (as opposed to its Bonjour code) serving a client on the same Mac.
- Launch at Login and the Mac menu bar item, by hand.
- A real change of network (Wi-Fi to Ethernet) while announcing.
- RadioMail 2 and JS8Call-Mobile actually listing an announcement. Only the tools and test client named above were used.
- The automatic checks on GitHub (CI). The workflow has never run.
- Announcing a TCI server that runs on a second real machine.
- The program opening your browser by itself.
- A real restart of the Mac's Bonjour service (`mDNSResponder`).
- A name collision between two different machines.
- The web page in Safari or on a phone.
- The systemd service actually running.

## Licence

MIT. See [LICENSE](LICENSE).
