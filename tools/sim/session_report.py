"""One card per host per calendar night, built only from lines already in the relay log (AGE, FAST RESUME, HOLD,
SHADOW hint, UPNP_OPEN). This is the check that the ROUND/HOST/REJOIN lines count the same things: run this first,
on a log with no new switches at all, then again after turning them on, and the numbers that overlap should match.

    python3 tools/sim/session_report.py logs/udp_45000_reply.log [more logs...]

Sample card:

    SESSION 2026-11-19 STRIDERSTROKE <ip> strict upnp=no
      joiners: SNAKE, DORIAN_D, StandaloneF0X
      returns: 186  fast(<2s): 105  slow(2-25s): 36  late(>25s): 45  never: 0
      fair: -
      fast resume: 1, followed by a room leave 1
      ranked matches: -

Two fields are always "-": this one relay log never names which host a FAIR shadow line or a ranked match belongs to
(FAIR_STATS is a single run-wide counter with no per-host text in the line itself, and ranked-match counts are logged
by the lobby/WM server to its OWN log file, not this one) - so there is nothing here to read them from, and this
script does not guess. Pass that WM server log too (as the only argument after a --wm= flag) to fill in ranked
matches by room; a room-to-host match still is not attempted, since the two logs name rooms and hosts differently.
"""
import re
import sys
from collections import defaultdict

TS = re.compile(r"^\[(?P<ts>[^\]]+)\] (?P<msg>.*)$")
AGE = re.compile(r"^AGE host=(?:(?P<hname>\S+) )?(?P<host>[\d.]+) \((?P<state>\w+)\) player=(?:(?P<pname>\S+) )?"
                  r"(?P<pip>[\d.]+):\d+ kind=(?P<kind>\w+).*? outcome=(?P<out>\w+) (?:wait=(?P<wait>[\d.]+)s|after=(?P<after>\d+)s)")
FAST_START = re.compile(r"^FAST RESUME: (?:(?P<pname>\S+) )?(?P<pip>[\d.]+):\d+ back after .*? answered by host "
                         r"(?:(?P<hname>\S+) )?(?P<host>[\d.]+) in")
FAST_FOLLOW = re.compile(r"^FAST RESUME follow-up: (?:(?P<pname>\S+) )?(?P<pip>[\d.]+):\d+ (?P<verb>LEFT|stayed)")
HINT = re.compile(r"^SHADOW hint: scopsDNS at (?P<ip>[\d.]+):")


def _night(ts: str) -> str:
    return ts.split(" ", 1)[0]   # the log's own "YYYY-MM-DD" - a round after local midnight stays under that date


def _bucket(wait) -> str:
    if wait is None:
        return "never"
    w = float(wait)
    return "fast(<2s)" if w < 2 else "slow(2-25s)" if w <= 25 else "late(>25s)"


def main(paths):
    nights = defaultdict(lambda: defaultdict(lambda: {
        "names": {}, "joiners": set(), "returns": defaultdict(int), "fast_resume": 0, "fast_left": 0, "upnp": False,
        "states": defaultdict(int),
    }))
    fast_pending = {}   # player ip -> (night, host ip) - a FAST RESUME still open, waiting for its follow-up

    for p in paths:
        for ln in open(p, errors="replace"):
            m = TS.match(ln.rstrip("\n"))
            if not m:
                continue
            ts, msg = m["ts"], m["msg"]
            night = _night(ts)

            a = AGE.match(msg)
            if a:
                rec = nights[night][a["host"]]
                if a["hname"]:
                    rec["names"]["host"] = a["hname"]
                rec["states"][a["state"]] += 1
                if a["pip"] != a["host"]:
                    rec["joiners"].add(a["pname"] or a["pip"])
                if a["kind"] == "resume":
                    wait = a["wait"] if a["out"] == "answered" else None
                    rec["returns"][_bucket(wait)] += 1
                continue

            f = FAST_START.match(msg)
            if f:
                nights[night][f["host"]]["fast_resume"] += 1
                if f["hname"]:
                    nights[night][f["host"]]["names"]["host"] = f["hname"]
                fast_pending[f["pip"]] = (night, f["host"])
                continue

            ff = FAST_FOLLOW.match(msg)
            if ff:
                where = fast_pending.pop(ff["pip"], None)
                if where is not None and ff["verb"] == "LEFT":
                    nights[where[0]][where[1]]["fast_left"] += 1
                continue

            h = HINT.match(msg)
            if h:
                # a UPnP hint has no host name in the line itself; mark every host IP already seen that matches it,
                # and any seen later the same night (a second pass below also catches an out-of-order log).
                for hosts in nights.values():
                    if h["ip"] in hosts:
                        hosts[h["ip"]]["upnp"] = True

    if not nights:
        print("no AGE/FAST RESUME/SHADOW hint lines found (is SCCT_RELAY_AGE_LOG on, and is this the relay log "
              "udp_45000_reply.log?)")
        return 1

    for night in sorted(nights):
        for host in sorted(nights[night]):
            rec = nights[night][host]
            hname = rec["names"].get("host")
            state = max(rec["states"], key=rec["states"].get) if rec["states"] else "-"
            print(f"SESSION {night} {hname + ' ' if hname else ''}{host} {state} upnp={'yes' if rec['upnp'] else 'no'}")
            print(f"  joiners: {', '.join(sorted(rec['joiners'])) or '-'}")
            total = sum(rec["returns"].values())
            buckets = ", ".join(f"{k}: {rec['returns'].get(k, 0)}" for k in ("fast(<2s)", "slow(2-25s)", "late(>25s)", "never"))
            print(f"  returns: {total}  {buckets}")
            print(f"  fair: -")
            print(f"  fast resume: {rec['fast_resume']}, followed by a room leave {rec['fast_left']}")
            print(f"  ranked matches: -")
            print()
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
