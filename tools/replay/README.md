# Replay tests for the router wait-module

`replay_test.py` starts the real `tools/ubigs_router_wm_server.py` (the lobby on 40005 and the ladder
copy on 44002) in a throwaway copy of this folder, talks to it over TCP like a PS2 would, and checks
the answers. Your live `state/`, `logs/` and `captures/` are never touched: every scenario gets its own
temporary folder with an empty `state/` and a test RSA key (`fixtures/test_rsa.json`: generated for
these tests only and used by no server, so it is safe to publish, unlike `state/shared_router_rsa.json`).

It runs with the switches you play with: it reads the `set SCCT_...` lines of `run_public_test.bat`
and every launcher it `call`s (88 variables at the time of writing). `--stack run_nat_even.bat` uses
the LAN launcher instead, `--stack none` none at all.

## Run it

From the scops2 folder, with the same Python that runs the server:

```
python tools\replay\replay_test.py
```

Takes about 30 seconds. It ends with `all passed` (exit code 0) or a list of problems (exit code 1).

## What it checks

1. **Replies against recorded ones.** Each scenario in `scenarios.py` has its replies saved in
   `golden/<name>.json`. Any reply that changes, appears or disappears is reported with where it is.
2. **No crashes.** Any `handler error`, `decode error` or Python traceback the server prints.
3. **No hangs.** Every lobby request the game waits on (it has a reply reader for it in `SC3_ON.ELF`,
   see `docs/WM_PROTOCOL_OPCODES.md`) must get a `['38'|'39', [subtype, ...]]` reply; without one the
   game stays on its waiting screen. `9` is left out: the game takes the GROUP_INFO push as its answer
   (`SCCT_R9=none`).
4. **Reply shape.** Those replies must be `[result, [subtype, [payload]]]`, and CREATE_ROOM's success
   payload `[room id, name, lobby id]`.

## When you change the server

- A reply changed on purpose (a fix): check the reported difference is the one you meant, then
  `python tools\replay\replay_test.py --record -s <scenario>` and commit the new golden file.
- A bug fixed or found: add a scenario for it to `scenarios.py` (copy one), record it, commit it.
- An open issue you don't want failing every run: add it to that scenario's `"known"` list. It is still
  printed at the end of every run. Remove it once the server is fixed.

`--record` runs every scenario twice and marks any value that differs between the two runs (`"*"` in
the golden file) as not compared. Today nothing differs.

## Replaying real sessions

The server saves every received chunk in `captures\tcp\router_wm_rx\*_rx.bin` (its `--save-rx-dir`).
Replay a folder of them, connection by connection, in their original order:

```
python tools\replay\replay_test.py --captures captures\tcp\router_wm_rx --rsa-key state\shared_router_rsa.json
```

`--rsa-key` must be the key file of the server that saved them, so the encrypted login frames decrypt
the same way. This mode reports crashes, and lobby requests that went unanswered. It has no golden
files: copy a short session that shows a bug into its own folder and keep it with the fix.

## Scenarios

`python tools\replay\replay_test.py --list`

| Scenario | What it does |
| --- | --- |
| stillalive | keep-alive echo |
| login_lobby | login, lobby list push, join the lobby, room list |
| create_join_leave | alice creates a room and joins it, bob joins, bob leaves (alice gets MEMBER_LEAVE), alice leaves (room removed) |
| host_disconnects | the host hangs up with a joiner in its room |
| join_missing_room | joining a room that doesn't exist is answered |
| malformed | an unknown subtype, short requests and a sender-0 frame don't kill the connection |
| ladder | ladder module: my-stats and ranking page queries |

Each test player connects from its own loopback address (127.0.0.10, .11, ...): the server treats a
player leaving from the room host's own LAN address as the host, so players sharing one address would
close each other's rooms.

## Known issue today

`malformed`: a JOIN_ROOM (`24`) with no room id gets no reply, so a game that sent one would wait
forever. The real game always sends a room id, so this is about robustness, not a bug seen in play.
