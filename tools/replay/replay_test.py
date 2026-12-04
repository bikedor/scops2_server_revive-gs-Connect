#!/usr/bin/env python3
"""Replay test harness for the router wait-module (tools/ubigs_router_wm_server.py).

It starts the real server in a throwaway copy of this folder (so nothing touches state/, logs/ or
captures/ of the live server), connects to it over TCP like a game would, sends GS frames, and checks
what comes back. Two sources of frames:

  scenarios  scripted sessions in scenarios.py (login, lobby, rooms, ladder...), built with this
             repo's own gsm library. Their replies are compared with golden/<name>.json.
  captures   .bin files the server saved (captures/tcp/router_wm_rx/*.bin), replayed per connection
             in their original order. Needs the live state/shared_router_rsa.json (--rsa-key) so the
             encrypted frames decrypt the same way.

Every run also checks, without any golden file:
  - the server logged no "handler error" or Python traceback, and did not exit;
  - every lobby request the PS2 game waits on (it has a reply reader for it in SC3_ON.ELF, see
    docs/WM_PROTOCOL_OPCODES.md) got a reply of that subtype; without one the game sits on its waiting
    screen;
  - replies are shaped as the game reads them: ['38'|'39', [subtype, [payload]]], and CREATE_ROOM's
    success payload is [room id, name, lobby id].

The environment is the one a launcher sets: --stack follows run_public_test.bat's `set` lines and
`call` chain (default), so the test runs with the switches you play with.

Usage (from this folder or anywhere):
  python tools/replay/replay_test.py                  check all scenarios against golden files
  python tools/replay/replay_test.py --record         (re)write the golden files
  python tools/replay/replay_test.py -s create_join   one scenario
  python tools/replay/replay_test.py --captures captures/tcp/router_wm_rx --rsa-key state/shared_router_rsa.json
  python tools/replay/replay_test.py --stack run_nat_even.bat   test with the LAN launcher's switches
Exit code 0 when everything passes.
"""

from __future__ import annotations

import argparse
import json
import os
import pathlib
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import time

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[1]
GOLDEN = HERE / "golden"

# Lobby subtypes the game waits on a reply for: it has a reader that starts with list[1] list[1]
# (into [subtype, [payload]]) in docs/WM_PROTOCOL_OPCODES.md, "Lobby replies and pushes".
# 9 (GROUP_INFO_GET) has a reader too, but the game takes the GROUP_INFO (53) push as its answer: the
# live launchers set SCCT_R9=none, and ubi-gs-go answers it the same way.
AWAITED = {3, 8, 10, 12, 14, 15, 17, 23, 24, 27, 30, 31, 33, 36, 40, 41}

# Seconds without traffic that end a step's reply window. The server pushes the room list (53) 0.3 s after a
# room changes and again ~0.6 s later (SCCT_REPUSH_DELAY), so the window must outlast both or the push lands in
# the next step on some machines and not others. Override with SCOPS_REPLAY_QUIET.
QUIET = float(os.environ.get("SCOPS_REPLAY_QUIET", "1.2"))


# ---------------------------------------------------------------- sandbox and environment

def stack_env(bat: str) -> dict[str, str]:
    """The SCCT_* variables a launcher sets: its `set` lines, then the files it `call`s (which set later,
    so they win, as in cmd)."""
    env: dict[str, str] = {}
    seen = set()

    def walk(name: str) -> None:
        p = ROOT / name
        if name in seen or not p.exists():
            return
        seen.add(name)
        raw = p.read_bytes()
        text = raw.decode("utf-16") if raw[:2] in (b"\xff\xfe", b"\xfe\xff") else raw.decode("utf-8", "replace")
        for line in text.replace("\r", "").split("\n"):
            s = line.strip()
            m = re.match(r'(?i)^set\s+"?([A-Za-z0-9_]+)=(.*?)"?\s*$', s)
            if m and m.group(1).upper().startswith("SCCT_"):
                env[m.group(1)] = m.group(2)
                continue
            m = re.match(r'(?i)^call\s+"?%~dp0([^"]+\.bat)"?', s)
            if m:
                walk(m.group(1))

    walk(bat)
    return env


def make_sandbox(rsa_key: str | None) -> pathlib.Path:
    box = pathlib.Path(tempfile.mkdtemp(prefix="scops_replay_"))
    skip = shutil.ignore_patterns("__pycache__", "scopsDNS", "certs", "captures", "logs", "state", "replay")
    for d in ("tools", "pylib", "ubi-gs", "ubi-gs-new"):
        if (ROOT / d).exists():
            shutil.copytree(ROOT / d, box / d, ignore=skip)
    (box / "state").mkdir()
    (box / "logs").mkdir()
    key = pathlib.Path(rsa_key) if rsa_key else HERE / "fixtures" / "test_rsa.json"
    if key.exists():
        shutil.copy(key, box / "state" / "shared_router_rsa.json")
    return box


def free_port() -> int:
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


class Server:
    """One router wait-module process in the sandbox, started as start_online_capture_ext.ps1 does."""

    def __init__(self, box: pathlib.Path, env: dict[str, str], name: str, ladder: bool, ladder_port: int, port: int):
        self.box, self.name, self.port = box, name, port
        self.log = box / "logs" / f"{name}_{port}.log"
        args = [sys.executable, "tools/ubigs_router_wm_server.py",
                "--bind", "127.0.0.1", "--port", str(port),
                "--proxy-ip", "127.0.0.1", "--proxy-port", str(ladder_port),
                "--keyex2-mode", "echo-client", "--post-ke2-push", "off",
                "--log-file", str(self.log.relative_to(box)), "--ct34-profile", "ct_ps2",
                "--user-db", "state/users.json", "--fixed-rsa-key-file", "state/shared_router_rsa.json"]
        e = {k: v for k, v in os.environ.items() if not k.upper().startswith("SCCT_")}
        e.update(env)
        if ladder:
            e["SCCT_LADDER_MODULE"] = "1"
        e["PYTHONPATH"] = os.pathsep.join([str(box / "pylib"), str(box / "tools")])
        e["PYTHONIOENCODING"] = "utf-8"
        self.out = open(box / "logs" / f"{name}_{port}.stdout", "w", encoding="utf-8")
        self.proc = subprocess.Popen(args, cwd=box, env=e, stdout=self.out, stderr=subprocess.STDOUT)
        deadline = time.time() + 20
        while time.time() < deadline:
            if self.proc.poll() is not None:
                raise RuntimeError(f"{name} exited at start:\n{self.output()[-3000:]}")
            try:
                socket.create_connection(("127.0.0.1", port), timeout=0.2).close()
                # the probe connection is logged as a connect/disconnect; that's fine
                return
            except OSError:
                time.sleep(0.1)
        raise RuntimeError(f"{name} did not start listening on {port}")

    def output(self) -> str:
        """What the server printed: every log line (log_line prints and flushes each one) and any crash.
        Its --log-file has the same lines, so it isn't read as well (that counted each problem twice)."""
        self.out.flush()
        p = self.box / "logs" / f"{self.name}_{self.port}.stdout"
        return p.read_text(encoding="utf-8", errors="replace") if p.exists() else ""

    def stop(self) -> None:
        if self.proc.poll() is None:
            self.proc.terminate()
            try:
                self.proc.wait(5)
            except subprocess.TimeoutExpired:
                self.proc.kill()
        self.out.close()


# ---------------------------------------------------------------- frames

class Codec:
    """Builds and reads GS frames with the repo's own library (ubi-gs/ubi-gs-master)."""

    def __init__(self):
        sys.path.insert(0, str(ROOT / "ubi-gs" / "ubi-gs-master"))
        sys.path.insert(0, str(ROOT / "pylib"))
        import gsm  # noqa: E402
        from data import List  # noqa: E402
        self.gsm, self.List = gsm, List

    def build(self, mtype: str, dl: list | None, b5: int = 0x41) -> bytes:
        """A player -> router frame (sender P, receiver R), as _build_gs_frame builds router -> player."""
        gsm = self.gsm

        class _Req:
            pass

        req = _Req()
        req.header = gsm.GSMessageHeader(bytes([0, 0, 6, 0, gsm.MESSAGE_TYPE[mtype].value, 0x14]))
        req.dl = None
        res = gsm.GSMResponse(req)
        res.header.property = gsm.PROPERTY.GS
        res.header.type = gsm.MESSAGE_TYPE[mtype]
        res.dl = self.List(dl) if dl is not None else None
        out = bytearray(bytes(res))
        out[5] = b5
        return bytes(out)

    def read(self, frame: bytes) -> dict:
        gsm = self.gsm
        try:
            m = gsm.Message(frame, b"")
        except Exception as e:  # GS_ENCRYPT with a key we don't have, or garbage
            prop = frame[3] >> 6 if len(frame) > 3 else -1
            t = frame[4] if len(frame) > 4 else -1
            name = gsm.MESSAGE_TYPE(t).name if t in {x.value for x in gsm.MESSAGE_TYPE} else str(t)
            return {"type": name, "undecoded": f"property {prop}, {len(frame)}B ({type(e).__name__})"}
        t = m.header.type
        out = {"type": t.name if hasattr(t, "name") else str(t)}
        if m.header.property != gsm.PROPERTY.GS:
            out["property"] = m.header.property.name
        if m.dl is not None:
            out["dl"] = plain(m.dl)
        return out


def plain(v):
    """A decoded payload as JSON-friendly values: strings, {"bin": hex}, lists."""
    if hasattr(v, "lst"):
        return [plain(x) for x in v.lst]
    if isinstance(v, list):
        return [plain(x) for x in v]
    if isinstance(v, (bytes, bytearray)):
        return {"bin": bytes(v).hex()}
    if hasattr(v, "bts"):
        return {"bin": bytes(v.bts).hex()}
    return str(v) if not isinstance(v, str) else v


def split_frames(buf: bytearray) -> list[bytes]:
    out = []
    while len(buf) >= 6:
        size = (buf[0] << 16) | (buf[1] << 8) | buf[2]
        if size < 6 or len(buf) < size:
            break
        out.append(bytes(buf[:size]))
        del buf[:size]
    return out


class Conn:
    def __init__(self, port: int, source: str = ""):
        # each player gets its own loopback address: the server treats a player leaving from the room
        # host's own LAN address as the host, so two players on one address would look like one
        try:
            self.sock = socket.create_connection(("127.0.0.1", port), timeout=5,
                                                 source_address=(source, 0) if source else None)
        except OSError as e:
            if not source:
                raise
            print(f"    warning: can't connect from {source} ({e}); using 127.0.0.1, so room host checks may differ")
            self.sock = socket.create_connection(("127.0.0.1", port), timeout=5)
        self.sock.setblocking(False)
        self.buf = bytearray()

    def drain(self) -> list[bytes]:
        while True:
            try:
                chunk = self.sock.recv(65536)
            except (BlockingIOError, InterruptedError):
                break
            except OSError:
                break
            if not chunk:
                break
            self.buf.extend(chunk)
        return split_frames(self.buf)

    def close(self) -> None:
        try:
            self.sock.close()
        except OSError:
            pass


# ---------------------------------------------------------------- running

def collect(conns: dict[str, Conn], codec: Codec) -> dict[str, list]:
    """Every frame that arrives on any connection until QUIET seconds pass with nothing new."""
    got: dict[str, list] = {}
    last = time.time()
    while time.time() - last < QUIET:
        time.sleep(0.03)
        for name, c in conns.items():
            frames = c.drain()
            if frames:
                last = time.time()
                got.setdefault(name, []).extend(codec.read(f) for f in frames)
    return got


def subst(v, names: dict[str, str]):
    """dl with "$name" strings replaced by values seen in earlier replies ($room: last created room id)."""
    if isinstance(v, list):
        return [subst(x, names) for x in v]
    if isinstance(v, str) and v.startswith("$") and v[1:] in names:
        return names[v[1:]]
    return v


def learn(received: dict[str, list], names: dict[str, str]) -> None:
    for frames in received.values():
        for r in frames:
            d = r.get("dl")
            try:
                if r["type"] == "LOBBY_MSG" and d[0] == "38" and d[1][0] == "12":
                    names["room"] = d[1][1][0]
            except (KeyError, IndexError, TypeError):
                pass


def run_scenario(sc: dict, codec: Codec, servers: dict[str, Server]) -> tuple[list, list[str]]:
    """Runs one scenario; returns its transcript and the problems found."""
    srv = servers[sc.get("server", "wm")]
    conns: dict[str, Conn] = {}
    names: dict[str, str] = {}
    addrs: dict[str, str] = {}
    transcript, problems = [], []
    for i, step in enumerate(sc["steps"]):
        op = step[0]
        entry = {"step": i, "op": op}
        if op == "connect":
            ip = addrs.setdefault(step[1], f"127.0.0.{10 + len(addrs)}")
            conns[step[1]] = Conn(srv.port, ip)
            entry["from"] = ip
            entry["conn"] = step[1]
        elif op == "close":
            conns.pop(step[1]).close()
            entry["conn"] = step[1]
        elif op == "send":
            _, who, mtype, dl = step
            dl = subst(dl, names)
            step = (op, who, mtype, dl)
            conns[who].sock.sendall(codec.build(mtype, dl))
            entry.update(conn=who, sent={"type": mtype, "dl": plain(dl) if dl is not None else None})
        elif op == "raw":
            _, who, hexbytes = step
            conns[who].sock.sendall(bytes.fromhex(hexbytes))
            entry.update(conn=who, sent={"raw": hexbytes})
        elif op == "sleep":
            time.sleep(step[1])
            continue
        entry["received"] = collect(conns, codec)
        learn(entry["received"], names)
        if op == "send":
            problems += check_reply(sc["name"], i, step, entry["received"].get(step[1], []))
        transcript.append(entry)
    for c in conns.values():
        c.close()
    time.sleep(0.2)
    return transcript, problems


def check_reply(name: str, i: int, step, replies: list) -> list[str]:
    """Checks the replies to one sent request against what the game reads."""
    _, who, mtype, dl = step
    out = []
    if mtype != "LOBBY_MSG" or not dl:
        return out
    try:
        sub = int(dl[0])
    except (TypeError, ValueError):
        return out
    mine = []
    for r in replies:
        d = r.get("dl")
        if r.get("type") == "LOBBY_MSG" and isinstance(d, list) and len(d) >= 2 and d[0] in ("38", "39") \
                and isinstance(d[1], list) and d[1] and d[1][0] == str(sub):
            mine.append(d)
    where = f"{name} step {i} ({who} LOBBY_MSG {sub})"
    if sub in AWAITED and not mine:
        out.append(f"{where}: no ['38'/'39', ['{sub}', ...]] reply; the game waits for one and would hang")
    for d in mine:
        if sub not in AWAITED:
            continue  # no reader for it in the game (21, for one, is read as just [result, [subtype]])
        if len(d[1]) < 2 or not isinstance(d[1][1], list):
            out.append(f"{where}: reply {d} is not ['38'|'39', [subtype, [payload]]]")
            continue
        payload = d[1][1]
        if sub == 12 and d[0] == "38":
            ok = len(payload) >= 3 and isinstance(payload[0], str) and payload[0].lstrip("-").isdigit() \
                and isinstance(payload[1], str) and isinstance(payload[2], str) and payload[2].lstrip("-").isdigit()
            if not ok:
                out.append(f"{where}: CREATE_ROOM success payload {payload} is not [room id, name, lobby id]")
    return out


def server_problems(servers: dict[str, Server], seen: dict[str, int], expected: list[str] = ()) -> list[str]:
    """New handler errors or tracebacks in the server logs since the last look (lines containing one of
    expected are left out: a scenario that sends bad input on purpose lists what it causes)."""
    out = []
    for name, s in servers.items():
        text = s.output()
        new = text[seen.get(name, 0):]
        seen[name] = len(text)
        for m in re.finditer(r"(?m)^.*(handler error|Traceback \(most recent call last\)|decode error).*$", new):
            if any(x in m.group(0) for x in expected):
                continue
            ctx = new[m.start(): m.start() + 600]
            out.append(f"{name}: {ctx.strip()}")
        if s.proc.poll() is not None:
            out.append(f"{name}: server exited with code {s.proc.returncode}")
    return out


# ---------------------------------------------------------------- golden files

VOLATILE = "*"


def mask(a, b):
    """a with every leaf that differs in b replaced by VOLATILE (values that change from run to run)."""
    if isinstance(a, dict) and isinstance(b, dict) and a.keys() == b.keys():
        return {k: mask(a[k], b[k]) for k in a}
    if isinstance(a, list) and isinstance(b, list) and len(a) == len(b):
        return [mask(x, y) for x, y in zip(a, b)]
    return a if a == b else VOLATILE


def diff(want, got, path="") -> list[str]:
    if want == VOLATILE:
        return []
    if isinstance(want, dict) and isinstance(got, dict):
        out = []
        for k in sorted(set(want) | set(got)):
            if k not in got:
                out.append(f"{path}/{k}: missing")
            elif k not in want:
                out.append(f"{path}/{k}: unexpected {json.dumps(got[k])[:200]}")
            else:
                out += diff(want[k], got[k], f"{path}/{k}")
        return out
    if isinstance(want, list) and isinstance(got, list):
        out = []
        for j in range(max(len(want), len(got))):
            if j >= len(got):
                out.append(f"{path}[{j}]: missing {json.dumps(want[j])[:200]}")
            elif j >= len(want):
                out.append(f"{path}[{j}]: unexpected {json.dumps(got[j])[:200]}")
            else:
                out += diff(want[j], got[j], f"{path}[{j}]")
        return out
    return [] if want == got else [f"{path}: want {json.dumps(want)[:200]}, got {json.dumps(got)[:200]}"]


# ---------------------------------------------------------------- captures

def capture_sessions(folder: pathlib.Path) -> list[tuple[str, list[pathlib.Path]]]:
    """Saved rx chunks grouped by the game connection they came from, in time order.
    Names: <ts>_<src ip>_<src port>_to_<local ip>_<local port>_rx.bin"""
    groups: dict[str, list[pathlib.Path]] = {}
    for p in sorted(folder.glob("*_rx.bin")):
        m = re.match(r"^(\d{8}_\d{6}_\d+)_(.+?)_(\d+)_to_", p.name)
        if m:
            groups.setdefault(f"{m.group(2)}:{m.group(3)}", []).append(p)
    return sorted(groups.items(), key=lambda kv: kv[1][0].name)


def replay_captures(folder: pathlib.Path, codec: Codec, servers: dict[str, Server], seen: dict) -> list[str]:
    problems = []
    sessions = capture_sessions(folder)
    if not sessions:
        return [f"no *_rx.bin files in {folder}"]
    print(f"replaying {len(sessions)} connection(s) from {folder}")
    for key, chunks in sessions:
        c = Conn(servers["wm"].port)
        n = 0
        for p in chunks:
            data = p.read_bytes()
            c.sock.sendall(data)
            n += 1
            got = collect({key: c}, codec).get(key, [])
            # lobby requests travel unencrypted: check the awaited ones were answered
            for f in split_frames(bytearray(data)):
                req = codec.read(f)
                if req.get("type") == "LOBBY_MSG" and isinstance(req.get("dl"), list):
                    problems += check_reply(f"[{key}] {p.name}", n, ("send", key, "LOBBY_MSG", req["dl"]), got)
        c.close()
        problems += [f"[{key}, {n} chunk(s)] {x}" for x in server_problems(servers, seen)]
        print(f"  {key}: {n} chunk(s)")
    return problems


# ---------------------------------------------------------------- main

def main(argv=None) -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("-s", "--scenario", action="append", help="run only these scenarios")
    ap.add_argument("--record", action="store_true", help="write golden files (runs each scenario twice to mark values that change)")
    ap.add_argument("--stack", default="run_public_test.bat", help="launcher whose SCCT_* switches to use, or 'none'")
    ap.add_argument("--captures", help="folder of saved *_rx.bin frames to replay")
    ap.add_argument("--rsa-key", help="state/shared_router_rsa.json of the server the captures came from")
    ap.add_argument("--keep", action="store_true", help="keep the sandbox folder (its logs) after the run")
    ap.add_argument("-l", "--list", action="store_true", help="list the scenarios")
    args = ap.parse_args(argv)

    sys.path.insert(0, str(HERE))
    from scenarios import SCENARIOS

    if args.list:
        for sc in SCENARIOS:
            print(f"{sc['name']:24} {sc['about']}")
        return 0

    env = {} if args.stack.lower() == "none" else stack_env(args.stack)
    print(f"switches from {args.stack}: {len(env)} SCCT_* variable(s)")
    codec = Codec()
    problems: list[str] = []
    known_all: list[str] = []

    def stack():
        """A fresh sandbox with both servers (each scenario starts from empty state)."""
        box = make_sandbox(args.rsa_key)
        wm_port, ladder_port = free_port(), free_port()
        servers: dict[str, Server] = {}
        try:
            servers["wm"] = Server(box, env, "router_wm", False, ladder_port, wm_port)
            servers["ladder"] = Server(box, env, "ladder_wm", True, ladder_port, ladder_port)
        except Exception:
            for s_ in servers.values():
                s_.stop()
            raise
        seen: dict[str, int] = {}
        server_problems(servers, seen)  # skip start-up output
        return box, servers, seen

    def stop(box, servers):
        for s_ in servers.values():
            s_.stop()
        if args.keep:
            print(f"    kept {box}")
        else:
            shutil.rmtree(box, ignore_errors=True)

    if args.captures:
        box, servers, seen = stack()
        try:
            problems += replay_captures(pathlib.Path(args.captures), codec, servers, seen)
        finally:
            stop(box, servers)
    else:
        chosen = [s_ for s_ in SCENARIOS if not args.scenario or s_["name"] in args.scenario]
        if args.scenario and len(chosen) != len(args.scenario):
            print(f"unknown scenario in {args.scenario}; see --list")
            return 2
        GOLDEN.mkdir(exist_ok=True)
        for sc in chosen:
            runs = []
            for _ in range(2 if args.record else 1):
                box, servers, seen = stack()
                try:
                    t, p = run_scenario(sc, codec, servers)
                    p += server_problems(servers, seen, sc.get("expect_log", []))
                finally:
                    stop(box, servers)
                runs.append((t, p))
            t1, p1 = runs[0]
            gfile = GOLDEN / f"{sc['name']}.json"
            if args.record:
                t2, p2 = runs[1]
                gfile.write_text(json.dumps(mask(t1, t2), indent=1) + "\n", encoding="utf-8")
                status = "recorded"
                p1 = p1 + [x for x in p2 if x not in p1]
            elif gfile.exists():
                d = diff(json.loads(gfile.read_text(encoding="utf-8")), t1)
                status = "ok" if not d else "CHANGED"
                p1 = p1 + [f"{sc['name']}: reply changed {x}" for x in d[:15]]
                if len(d) > 15:
                    p1.append(f"{sc['name']}: ... and {len(d) - 15} more differences")
            else:
                status = "no golden file (run with --record)"
            p1 = list(dict.fromkeys(p1))
            known = [x for x in p1 if any(k in x for k in sc.get("known", []))]
            p1 = [x for x in p1 if x not in known]
            if p1:
                status = "recorded, with problems" if args.record else "FAIL"
            elif known:
                status += f" ({len(known)} known issue(s))"
            print(f"  {sc['name']:24} {status}")
            problems += p1
            known_all.extend(known)

    if known_all:
        print(f"\n{len(known_all)} known issue(s), not failing the run (see 'known' in scenarios.py):")
        for p in known_all:
            print(" -", p)
    if problems:
        print(f"\n{len(problems)} problem(s):")
        for p in problems:
            print(" -", p.replace("\n", "\n   "))
        return 1
    print("\nall passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
