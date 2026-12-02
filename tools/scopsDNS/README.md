# SCOPS (scopsDNS) - Windows V8.20, Mac / Linux V8.23

Helper for Splinter Cell Chaos Theory PS2 online (SCOPS). It checks that your network lets the PS2 reach the SCOPS DNS
(38.49.212.120), can run a local DNS if your network blocks it, and can open your router's ports with UPnP when you host.
Unzip the whole folder first (keep `bin` next to the launchers).

## Windows
1. Double-click **SCOPS.exe**. Windows may say "protected your PC" (not code-signed): **More info -> Run anyway**.
   If antivirus blocks it, use **SCOPS_UPnP_Check.bat** instead (same window). Keep `SCOPS_UPnP_Check.ps1` and `scopsDNS.ps1` beside them.
2. **DNS** (everyone): green check = put **38.49.212.120** in both DNS entries on the PS2 / PCSX2.
   If it is red, your network redirects DNS: press **Start local DNS**, put the address it shows in BOTH DNS entries, keep the window open.
3. **Hosting (UPnP)** (only if you host): pick what you host with, then press **Check UPnP**.
   - **Real PS2** or **PCSX2 PCAP Bridged**: start the game's online menu, press **Find my PS2** (or type its address).
   - **PCSX2 Sockets**: the address becomes this PC. Windows asks once to allow UDP 3658 and 10070-10080.
   - **PS3 with PS2 support** (untested): press **Find my PS3**.
4. Leave the window open while you host; closing it removes the forwards. Turn any VPN off while hosting.
5. Send a screenshot of the window after the **Router test** line appears - it helps us.

Undo firewall rules: **Remove firewall rules.bat**.

## Mac and Linux (no Python)
- **Mac:** right-click **SCOPS-Mac.command** -> **Open**. See `README_MAC.txt`.
- **Linux:** `chmod +x SCOPS-Linux.sh` then `./SCOPS-Linux.sh`.
A browser window opens (title says SCOPS V8.23). Your password is only for port 53. Leave the terminal open.
Remove firewall rules: `sudo ./start_scopsDNS.sh --close-firewall`. Source: `src/main.go` (build notes in `src/BUILD.txt`).

## What it does and what it sends (safety)
- No installer, no downloads, no registry or startup changes, no accounts. Everything runs from this folder.
- It talks to: the SCOPS server (38.49.212.120) for the DNS test and, if your router has a public address, one small
  "UPnP open" hint; public resolvers 1.1.1.1 / 8.8.8.8 / 9.9.9.9 to test for DNS hijacking; and your own router (UPnP).
  It does not send files, passwords, usernames or browsing data. Logs stay in this folder.
- Windows asks for administrator permission (UAC) only to add or remove the firewall rules named `scopsDNS-*`.
  Mac/Linux ask for your password only so local DNS can use port 53. Say no and the rest still works.
- The Mac/Linux window is only reachable from your own computer and needs a random key printed in the terminal.
- Local DNS answers game names with the SCOPS address and forwards everything else. Use it on your home network only:
  never port-forward port 53 from your router.
- SCOPS.exe is not code-signed, so Windows or antivirus may warn. Use `SCOPS_UPnP_Check.bat` instead (same program),
  or read `SCOPS_UPnP_Check.ps1` / `src/main.go` yourself - nothing is hidden.

## Good to know
- UPnP is an extra, not a requirement. If it does not help on your router, you can still host - the SCOPS relay gets players to you.
  Best option: forward UDP 3658 and 10070-10080 to the PS2 by hand (press **Open my router**). DMZ only as a last resort, for a PS2 only.
- The PS2 / PCSX2 must be on the same network as this computer (not guest Wi-Fi), and this computer must stay on while local DNS runs.
- Use this computer for BOTH DNS entries when using local DNS; a public DNS as secondary would send the game to Ubisoft's old servers.
- Behind CGNAT, UPnP cannot make you reachable; you can still join through the relay.
- Max players in a match is 4 (2v2).

## Credits
Idea and console instructions from insigniaDNS (Insignia) and sudomemoDNS (Team Sudomemo, MIT licence, see
`LICENSE-sudomemoDNS-insigniaDNS.txt`). Not affiliated with Ubisoft, Sony, Insignia or Sudomemo.
