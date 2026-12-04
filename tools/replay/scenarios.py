"""Scripted sessions for replay_test.py.

Each scenario is a list of steps on named connections:
  ("connect", who)                 open a TCP connection to the server ("wm" by default, or "ladder")
  ("send", who, TYPE, dl)          send a GS message (P -> R) with payload dl; "$room" is the room id
                                   from the last CREATE_ROOM success reply
  ("raw", who, "hex")              send raw bytes
  ("close", who)                   hang up
  ("sleep", seconds)
After every step except sleep, everything that arrives on every open connection is recorded.

Optional keys: "server" ("wm", the default, or "ladder": the SCCT_LADDER_MODULE=1 copy on 44002);
"expect_log" (log lines the scenario causes on purpose, not reported); "known" (open issues: reported,
but they don't fail the run; remove the entry once the server is fixed).

Request shapes are the ones the handlers in tools/ubigs_router_wm_server.py document (the comments at
each LOBBY_MSG subtype, taken from Chaos Theory PS2 captures). Add a scenario for every bug you fix,
then run replay_test.py --record -s <name> once and commit the golden file.
"""

GAME = "SPLINTERCELL3PS2US"


def room_blob(ip: str = "127.0.0.1", port: int = 3658, name: str = "Cinema") -> bytes:
    """A 96-byte CREATE_ROOM group info: map name in the first half, then two 24-byte address slots
    (ASCII IP, binary IP, big-endian port) at 48 and 72, as _rewrite_room_blob reads them."""
    b = bytearray(96)
    b[1:2 + len(name)] = name.encode() + b"\x00"
    raw = bytes(int(x) for x in ip.split("."))
    for off in (48, 72):
        b[off:off + 16] = ip.encode().ljust(16, b"\x00")
        b[off + 16:off + 20] = raw
        b[off + 20:off + 22] = port.to_bytes(2, "big")
    return bytes(b)


def login(who: str) -> list:
    """Wait-module login, friends bootstrap and lobby login, as the game does after connecting."""
    return [
        ("connect", who),
        ("send", who, "LOGINWAITMODULE", [who]),
        ("send", who, "LOGINFRIENDS", [b"\x00\x00\x00\x00", b"\x00\x00\x00\x00"]),
        ("send", who, "LOBBY_MSG", ["21", [GAME]]),
    ]


def join_lobby(who: str) -> list:
    return [
        ("send", who, "LOBBY_MSG", ["23", ["1", "", "320"]]),
        ("send", who, "LOBBY_MSG", ["9", ["1", "256"]]),
    ]


def create_room(who: str, name: str = "ABC") -> list:
    """CREATE_ROOM, then the host joins its own room, as the game does (the launchers' SCCT_HOST_JOIN_REPLY
    answers that join)."""
    return [
        ("send", who, "LOBBY_MSG", ["12", ["1", name, GAME, "5", "4", "0", room_blob(), "", "1534654573", "1.0", b""]]),
        ("send", who, "LOBBY_MSG", ["24", ["$room", "", "128", "0", "1.0"]]),
    ]


LADDER_MY = ["GEN_LEVEL", "GEN_SCORE", "SPY_LEVEL", "SPY_SCORE", "SEN_LEVEL", "SEN_SCORE", "GEN_GAMES", "NB_DISC"]
LADDER_PAGE = ["ALIAS", "GLOBAL_RANK", "GEN_LEVEL", "GEN_SCORE", "GEN_GAMES", "GEN_WON", "GEN_WINRATIO",
               "GEN_TIME", "SPY_TIME", "SEN_TIME"]


def ladder_query(seq: str, req: str, tab: str, qtype: str, args: list, cols: list, sort: list) -> list:
    return ["1281", seq, ["1", [req, GAME, "0", tab, [qtype, args], [cols, sort, []]]]]


SCENARIOS = [
    {
        "name": "stillalive",
        "about": "keep-alive is echoed",
        "steps": [("connect", "a"), ("send", "a", "STILLALIVE", None)],
    },
    {
        "name": "login_lobby",
        "about": "login, lobby list push, join the lobby, room list",
        "steps": login("alice") + join_lobby("alice"),
    },
    {
        "name": "create_join_leave",
        "about": "alice creates a room, bob sees it and joins, bob leaves, alice leaves",
        "steps": login("alice") + join_lobby("alice") + create_room("alice") + login("bob") + join_lobby("bob") + [
            ("send", "bob", "LOBBY_MSG", ["24", ["$room", "", "128", "0", "1.0"]]),
            ("send", "bob", "LOBBY_MSG", ["8", ["$room"]]),
            ("send", "alice", "LOBBY_MSG", ["8", ["$room"]]),
        ],
    },
    {
        "name": "host_disconnects",
        "about": "the host hangs up with a joiner in its room",
        "steps": login("alice") + join_lobby("alice") + create_room("alice") + login("bob") + join_lobby("bob") + [
            ("send", "bob", "LOBBY_MSG", ["24", ["$room", "", "128", "0", "1.0"]]),
            ("close", "alice"),
            ("send", "bob", "LOBBY_MSG", ["9", ["1", "256"]]),
        ],
    },
    {
        "name": "join_missing_room",
        "about": "joining a room that doesn't exist must still be answered (the game waits)",
        "steps": login("bob") + join_lobby("bob") + [
            ("send", "bob", "LOBBY_MSG", ["24", ["4242", "", "128", "0", "1.0"]]),
            ("send", "bob", "STILLALIVE", None),
        ],
    },
    {
        "name": "malformed",
        "about": "bad requests don't kill the connection",
        # the sender-0 frame is sent on purpose; the server logs it and skips it
        "expect_log": ["decode error: 0 is not a valid SENDER_RECEIVER"],
        # open: a JOIN_ROOM without a room id gets no reply (the game would wait). The real game always
        # sends one, so this is about robustness, not a seen bug.
        "known": ["(eve LOBBY_MSG 24): no ['38'/'39', ['24', ...]] reply"],
        "steps": login("eve") + [
            ("send", "eve", "LOBBY_MSG", ["99", []]),            # unknown subtype
            ("send", "eve", "LOBBY_MSG", ["12", ["1"]]),         # CREATE_ROOM with 1 of 11 fields
            ("send", "eve", "LOBBY_MSG", ["24", []]),            # JOIN_ROOM without a room id
            ("raw", "eve", "00000601" "3a" "01"),                # STILLALIVE with sender 0
            ("send", "eve", "STILLALIVE", None),                 # still answered?
        ],
    },
    {
        "name": "ladder",
        "about": "ladder module: my-stats and ranking page queries",
        "server": "ladder",
        "steps": [
            ("connect", "alice"),
            ("send", "alice", "LOGINWAITMODULE", ["alice"]),
            ("send", "alice", "PROXY_HANDLER", ladder_query("1", "1", "0", "2", ["alice"], LADDER_MY, [])),
            ("send", "alice", "PROXY_HANDLER", ladder_query("2", "2", "0", "3", ["0", "31"], LADDER_PAGE, ["GEN_SCORE", "0"])),
        ],
    },
]
