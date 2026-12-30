# SliceLink

**[Overview page](https://va3mw.github.io/SliceLink/)**

SliceLink is a small helper, or "wedge", application for Windows. It lets a Morconi
CW interface, which can only connect to a FlexRadio by IP address, use a radio at
another site through SmartLink. No VPN is needed. It also works for other applications
that need a secure SmartLink connection to the radio but have no SmartLink client of
their own: see [Other apps](#other-apps).

```text
           your site                                   the radio's site
Morconi ─────────────> PC running SliceLink ──SmartLink──> FlexRadio
       IP address and port
```

The Morconi connects to the PC as if the PC were the radio. SliceLink signs in to
SmartLink and passes the connection through.

![SliceLink with a Morconi connected](docs/main.jpg)

**Status: early version.** A Morconi has keyed an AU-520 through SliceLink
over SmartLink. What happens when the connection is lost while transmitting has been
tested only with a simulated radio. Please report problems in
[Issues](https://github.com/va3mw/SliceLink/issues).

## What you need

- A Windows 10 or 11 PC **on the same network as the Morconi**, switched on
  whenever you operate.
- A FlexRadio already set up for SmartLink, and its SmartLink email and password.
  **Check this first:** if SmartSDR can't reach the radio over SmartLink from
  your site, SliceLink can't either.
- Port forwarding or UPnP at the radio's site. SliceLink does not support
  SmartLink's hole punching.

## Set it up

### 1. Start SliceLink and sign in

1. Download `SliceLink-<version>.exe` from
   [Releases](https://github.com/va3mw/SliceLink/releases) and run it. You can
   [install it](#install-it-optional) later. Windows may warn that it doesn't recognize the app.
2. Click **Sign in...** and use the radio owner's SmartLink email and password.
   The password is not saved, but you stay signed in.
3. Choose the radio in the **Radio** list.

### 2. Turn on the local gateway

Switch on **Local gateway**. It turns green and shows this PC's address.
Programs on this PC can use that address or `127.0.0.1`.

> **The local gateway must be on, and SliceLink must be running, or nothing can
> connect.** SliceLink remembers the setting the next time it starts.

### Let SliceLink through the firewall

If the PC's firewall is on, it must let SliceLink accept connections, or the Morconi
can't reach it. **You don't need to turn the firewall off.**

**Windows Firewall** normally asks the first time you turn on the local gateway. Tick
**Private networks** only and click **Allow access**.

If it didn't ask, or you clicked Cancel, SliceLink says so in red under **Local
gateway**. Click **Allow through firewall** and give Windows permission. This adds a
rule named SliceLink that lets devices on your local network connect to SliceLink, and
only on private networks. If a Windows rule was blocking SliceLink, it is switched off.
SliceLink never changes the firewall unless you click that button.

If Windows treats your own network as public, SliceLink offers **Open network settings**
instead. Open the properties of the network you use, change its type to **Private
network**, then come back to SliceLink.

To do it by hand:

1. Open **Windows Security > Firewall & network protection > Allow an app through
   firewall** and click **Change settings**.
2. Find **SliceLink** in the list and tick it and its **Private** box. If it isn't
   listed, use **Allow another app...** and browse to the SliceLink program.
3. In **Settings > Network & internet**, open the properties of the network you use and
   check that its type is **Private network**. On a public network, Windows ignores the
   permission you just gave.

Windows remembers this for each program file, so it can ask again after you install
SliceLink or run a newer download.

**Another firewall or security program**, which SliceLink can't check: allow incoming connections to SliceLink from
your local network, on TCP and UDP, for each port in the client list (4992 for the
first). Apps that use audio or a panadapter also need UDP 4991 to 4993.

This is only about the PC. Don't forward these ports in your router: SliceLink
connects out to the radio by itself.

### 3. Point the Morconi at the PC

Click **Help** in SliceLink to see the address and port to enter, with **Copy**
buttons.

![The Help screen](docs/help.jpg)

- **IP address:** the one SliceLink shows. This is the **PC's** address, not the
  radio's.
- **Port:** the port of its entry in the client list. The first is 4992, the normal
  FlexRadio port. Give each further device or application its own: see
  [Which port to use](#which-port-to-use).

These go in the Morconi's configuration file: see
[Morconi settings](#morconi-settings) below.

#### Which port to use

4992 is the FlexRadio's normal port, and SliceLink's first entry uses it. **Only one
application should use 4992.** If an application lets you choose the port it connects
to, give it a port of its own, such as 14992 or 14993, to avoid conflicts:

| Application | Port in SliceLink, and in the application |
|---|---|
| Morconi, or an application that can only use 4992 | 4992 |
| Second application | 14992 |
| Third application | 14993 |

Click **Add...** for each one. SliceLink suggests 14992, then 14993 and so on, and tells
you if another program on the PC already uses a port. The number must be the same in
SliceLink and in the application. The radio's own port stays at 4992: these numbers are
only for connecting to SliceLink.

### 4. Allow it

SliceLink refuses anything it hasn't seen before, because whatever it accepts can
transmit. The refused address appears at the bottom of the list. Click **Allow**,
then connect again. You do this once per device.

![Allowing a new device](docs/allow.jpg)

The entry now says **Connected**.

Finally, reserve two addresses in your router so this keeps working: the PC's,
which the device connects to, and the device's, which is on SliceLink's allowed
list.

## Morconi settings

The Morconi also needs SmartSDR or a Maestro connected to the radio, because it keys
on behalf of that station.

1. Put the Morconi's SD card in the PC and open `MORCONI.CFG` in Notepad.
2. Change these three lines. **Help** in SliceLink shows them filled in.

   | Line | Set it to |
   |---|---|
   | `FlexIP` | The address SliceLink shows |
   | `FlexPort` | The port of the Morconi's entry in SliceLink, normally 4992 |
   | `FlexDelay` | 3000, to give SmartLink time to connect |

3. Leave `Use DNS` set to `FALSE`.
4. Save the file, put the card back and restart the Morconi. After you click
   **Allow** it tries again by itself.
5. The Morconi sends "K" or "C" in Morse, depending on its firmware, when it has
   reached the radio.
6. Connect a dummy load or set low power, put the transmit slice in CW with break-in
   on, and send a few characters.

There is a complete [example file](#example-morconicfg) below.

## Install it (optional)

SliceLink runs from wherever you saved it. In **Settings > Install & updates** you can
also use:

- **Install SliceLink:** copies it to `C:\Program Files\SliceLink`, adds it to
  **VA3MW Tools** in the Start menu, offers a desktop shortcut and restarts from
  there. Windows asks for administrator permission. Your sign-in and settings are
  kept. If Windows Firewall asks again, [allow private networks](#let-slicelink-through-the-firewall)
  only.
- **Add to VA3MW Tools (Start menu)** and **Add desktop shortcut:** add a shortcut to
  the copy you are running, without installing it.
- **Check for updates:** downloads a newer version, if there is one, and puts it in
  the same place. Windows asks for permission if SliceLink is installed.

To remove SliceLink, sign out and close it, then delete `C:\Program Files\SliceLink`,
its shortcuts and `%APPDATA%\SliceLink`, which holds its settings and logs. If you used
**Allow through firewall**, also delete the SliceLink rule in Windows Security.

## If something doesn't work

| What you see | What to do |
|---|---|
| **No internet connection** in red | The PC is offline. SliceLink reconnects by itself. |
| Nothing under the client's entry | Check that **Local gateway** is on (green), that the device has the address and port SliceLink shows, that both are on the same network, and that the PC's [firewall lets SliceLink through](#let-slicelink-through-the-firewall). If the PC has more than one network, choose the device's in **Settings > Listen on**. |
| The app doesn't list the radio | SliceLink isn't announced on the network. The app must let you enter an IP address. |
| "Tried to connect and was refused" | Click **Allow**. If the device's address has changed, allow the new one. |
| **Port In Use** | Another program has that port. Close it, or use **Edit...** to choose another port and change the device to match. |
| "The radio's site needs port forwarding or UPnP" | Fix SmartLink at the radio's site. SmartSDR shows its SmartLink port status. |
| Fails when the PC is at the radio's own site | The connection goes out to the internet and back, which some routers don't allow. Try from another site. |
| Morconi connected, but no CW | Check that SmartSDR or a Maestro is connected, the slice is in CW and break-in is on. Then try a larger `FlexDelay`. |
| "The radio's certificate has changed" | Expected after some firmware updates or a radio swap. If you know why, click **Accept new certificate** under the message. |
| "The client stopped responding" | The device lost power or its network. It can reconnect when it is back. |
| No audio, meters or panadapter in an app | Check the radio's UDP port forward. If the app runs on the SliceLink PC, close SmartSDR and DAX there, as they use the same UDP ports. |

If you're still stuck, look at **Log...**. **Folder** opens the daily files, which are
kept for 14 days. To record every radio command as well, close SliceLink and start it
from a command prompt with `-capture` after the file name.

### Report a problem

**About > Report a problem...** does most of the work:

1. It checks that you have the latest version, and offers the update if not.
2. Make the problem happen again on that version, and tick the box.
3. **Save report** puts a text file in your Documents folder and opens it. It holds your
   settings, SliceLink's status, the recent log and the details of any crash.
4. Read it, then click **Copy report and open GitHub**. Paste it into the new issue and
   fill in the first three parts. You need a free GitHub account.

Email addresses, serial numbers, call signs, radio names and network addresses are
replaced with labels such as `[network 1, device 2]`. Client names are kept. SliceLink
sends nothing itself. The files in the log folder are not cleaned up this way, so don't
post those.

## Transmit safely

- **Keep another way to stop the radio.** If a client disconnects while
  transmitting, SliceLink tells the radio to stop. If the client loses power or its
  network, SliceLink needs about 11 seconds to notice. If the PC's own connection
  fails, SliceLink can't reach the radio at all.
- **Client ports have no password.** Any device you allow has full control of the
  radio. Never forward these ports from the internet.
- Commands to the radio are encrypted. Audio and panadapter streams are not:
  SmartLink sends them as plain UDP.

## The main window

- **Client list.** One entry per device, each with its own port. Use **Add...** for
  a second device; SliceLink suggests a [free port](#which-port-to-use). **Drop** disconnects a device.
- **Round trip.** The time from this PC to the radio and back, averaged over one
  second. SliceLink times the replies to the client's own pings and CW commands, so
  it sends nothing extra. It does not include the hop from the device to the PC,
  and shows "–" for a client that sends neither.
- **Auto reconnect** (Settings, on by default). Retries SmartLink, busy ports and a
  changed PC address. If the link drops while a device is connected, SliceLink
  closes that connection and the device has to connect again.
- **Check for updates** (Settings). Looks for a newer release on GitHub, asks before
  installing it, and checks the download's SHA-256.

## Example MORCONI.CFG

Version 1.5 of the file, by N5NHJ. The lines to change are marked `<<<`.

```ini
; MORCONI Config file for Flex radios
; Version 1.5
;
; N5NHJ Feb 1,2025
;
Startup Delay: 250           ; Allows peripheral equipment to settle at power up. Default 250ms
Debounce: 0                  ; 0 if using Electronic Keyers, 30ms should be ok for straight key or "bug", 5ms for paddles (Default=0)
Sidetone: ON                 ; ON, OFF
Sidetone Freq: 600           ; Hz 100 - 2000
Sidetone Volume: 80          ; 0 - 100
Keyer Enabled: 0             ; MORCONI internal keyer 0=disabled, 1=IAMBIC, 2=CURTIS A, 3=CURTIS B, 4=LOGIKEY CMOS SUPERKEYER, 5=ULTIMATIC
Keyer Minspeed: 15           ; Min speed for the internal keyer
Keyer Maxspeed: 45           ; Max speed for the internal keyer
Keyer Weight: 50             ; dot/space ratio
Keyer Reverse: FALSE         ; Reverse the Dot/Dash pins
Keyer KFactor: 0             ; milliseconds to compensate for Transmitter delay
Keyer LogiFactor: 33         ; Logikeyer Dash memory delay, % of the dash time. Very sensitive!
PCKeyer: 0                   ; Computer keying option 0=disabled, 1=RTS, 2=DTR
Memory1: CQ DE N5NHJ K       ; Memory button 1 <NOT SUPPORTED YET>
Memory2: 5NN                 ; Memory button 2 <NOT SUPPORTED YET>
Memory3: TU                  ; Memory button 3 <NOT SUPPORTED YET>
Memory4: DE N5NHJ            ; Memory button 4 <NOT SUPPORTED YET>
Use DNS: FALSE               ; Enable or disable Flex Radio or Router DNS name lookup
;FlexURL: myradio.mydomain.com; Local or remote FLex Radio or Router DNS name
FlexIP: 192.168.1.20         ; <<< the address SliceLink shows
FlexPort: 4992               ; <<< the port of the Morconi's entry in SliceLink
FlexDelay: 3000              ; <<< time for SmartLink to connect, in milliseconds
FlexTimeOut: 1000            ; TCP Connection delay
Static IP: FALSE             ; True, False. Static IP or DHCP configuration for the Teensy interface
TeensyDebug: FALSE           ; Enable debug messages to the Teensy serial console
; The following TCP/IP parameters are used only if Static IP is true or if the DHCP server is not responding
TeensyIP: 10.10.10.2
TeensyGateway: 10.10.10.254
TeensyMask: 255.255.255.0
TeensyDNS: 8.8.8.8
```

## Using another app or device

### DXLab Commander together with a Morconi

> **Not tested yet.** This should work, because Commander lets you enter the radio's
> address and port. If you try it, please say how it went in an
> [issue](https://github.com/va3mw/SliceLink/issues).

One copy of SliceLink can serve both at the same time. Each needs its own port:

1. In SliceLink, click **Add...**, enter the name `DXLab` and a free port, for example
   `14992`. The Morconi keeps its own entry on 4992.
2. In Commander's radio settings, choose the Flex Signature model, then enter the
   **IP address** SliceLink shows (or `127.0.0.1` if DXLab runs on the same PC) and `14992` as the **IP port**. DXLab describes these
   boxes on its [Flex Signature page](https://www.dxlabsuite.com/dxlabwiki/FlexSignature).
3. SliceLink refuses the first try. Click **Allow** under the client list, then connect
   again.

> Allowing a PC's address, or `127.0.0.1`, lets any program on that PC use the radio
> through SliceLink, including transmit.

### Other apps

> **Only for applications that connect straight to the radio over the network.** It is
> not for audio devices, or for programs that can use CAT, DAX or
> [SliceTCI](https://github.com/va3mw/SliceTCI). Use those instead.

To such an app, SliceLink is a **raw socket tunnel** to the radio:

```
app  <-- plain TCP socket -->  SliceLink  <-- SmartLink (encrypted) -->  radio
```

The app opens a normal TCP socket to the address and port SliceLink shows, exactly as
it would to port 4992 on a radio on the local network. What it sends goes to the radio,
and what the radio sends comes back. The app needs no SmartLink support, sign-in or
encryption of its own.

- **What it needs:** a place to enter the radio's IP address and port. Apps that only
  find radios automatically won't work, because SliceLink does not announce itself.
- **Start of the connection:** wait for the radio's usual `V` (version) and `H` (handle)
  lines before sending commands. They took about 0.3 seconds over SmartLink in our test,
  and can take up to 45 seconds if SliceLink has to retry.
- **No sound devices or COM ports:** SliceLink does not create any, so there is nothing
  to pick in a program's audio or CAT settings.
- **Not quite raw:** SliceLink handles two commands itself, because SmartLink needs it.
  See [Technical details](#technical-details).

Only the Morconi has been tested so far.

Up to 8 clients can connect at once, but the radio's own client limits still apply.

## Technical details

Each client gets its own SmartLink connection, so the radio counts it as a separate
client. Lines pass through unchanged, except:

| Client sends | SliceLink does |
|---|---|
| `client udpport N` | Answers it itself. SmartLink has no such command; SliceLink registers its own UDP port with `client udp_register` and passes the radio's streams on to port N. |
| `client ip` | Replaces the public address in the reply with the client's LAN address. |

- SliceLink uses the TCP ports in the list, and UDP 4991, 4992 and 4993, on one LAN
  address and on `127.0.0.1` for programs on the same PC. It does not announce itself on the network.
- When a session ends, SliceLink unkeys if needed, sends the radio the `0x04`
  goodbye marker, closes the connection and stops the UDP registration.
- The sign-in key is encrypted for your Windows user. The radio's certificate is
  remembered on first use.
- To detect an internet outage, SliceLink opens a connection to google.com, cnn.com
  or cloudflare.com every 30 seconds. It requests no page.

### Build

Needs Go and Wails v2. A copy built from this repository alone cannot sign in to
SmartLink; use a released exe for that.

```sh
sh build.sh
go test ./...
```

## About

Written by Michael Walker VA3MW and Claude. SliceLink is an independent project, not
related to FlexRadio, which does not make or support it. FlexRadio, SmartSDR and
SmartLink are trademarks of FlexRadio Systems.

## License

[MIT](LICENSE)
