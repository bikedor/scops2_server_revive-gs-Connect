SCOPS for Mac and Linux - Splinter Cell Chaos Theory PS2 online
================================================================
No Python. The window is a program in the bin folder. It opens in your browser.
Source is in src/main.go if you want to read or rebuild it.

Mac
1. Unzip the whole folder (Desktop is fine). Keep SCOPS-Mac.command and the bin folder together.
2. Right-click (or Control-click) SCOPS-Mac.command and choose Open, then Open again.
   macOS asks this once because the file is not from the App Store.
   If it still refuses: System Settings > Privacy & Security, scroll down, click Open Anyway.
   If it says you do not have appropriate access privileges: open Terminal, type cd and a space,
   drag this folder onto the Terminal window, press Return, then type:
     chmod +x SCOPS-Mac.command
   and press Return. Open it again.
3. Type your Mac password when asked (nothing appears while you type). That is only so local DNS
   can use port 53. You do not install anything.
4. A browser window opens: SCOPS V8.23. If it does not, the Terminal prints the address.
   Paste that whole address into the browser (it has a key at the end). Leave the Terminal open.
   Closing it removes any forwards this window added.

Linux
1. Unzip the whole folder. In that folder run:
     chmod +x SCOPS-Linux.sh
     ./SCOPS-Linux.sh
2. Type your password when asked. A browser window opens. If it does not, paste the address
   the terminal printed. Leave the terminal open.

Windows
Double-click SCOPS.exe. That window still says SCOPS V8.20. Do not use the Mac or Linux file on Windows.

Playing (everyone)
- Press Check DNS.
  - No hijack: on the PS2 set DNS to manual and type 38.49.212.120 in BOTH DNS boxes. You can close the window.
  - DNS redirected: press Start local DNS (not Check UPnP), type the address shown (three digits in each box, like 192.168.001.010)
    in BOTH DNS boxes, and keep the window open.

Hosting (optional)
- Real PS2 or PCSX2 PCAP Bridged: start the game's online menu, press Find my PS2, then Check UPnP.
- PCSX2 Sockets: pick that. The address becomes this computer. On Linux, Check UPnP also opens
  UDP 3658 and 10070-10080 in the firewall. On Mac, allow PCSX2 in System Settings if the firewall is on.
- PS3 with PS2 support: untested. Only early PS3s play PS2 games (CECHA/CECHB fully, CECHC/CECHE partly).
  Find lists later Sony devices too, so check it is the PS3.
- Press Stop when you are done, or close the terminal. That removes forwards this window added.
- Open my router opens the router page and shows the hand-made forward: UDP 3658 and UDP 10070-10080,
  a fixed address for the console, do not mix with UPnP, and for ASUS leave acceleration on with no DMZ.
- Forwarding those ports by hand is as good as or better than UPnP.

The PS2 must be at the online menu (past the network connection screen) and on the same network, not guest Wi-Fi.
