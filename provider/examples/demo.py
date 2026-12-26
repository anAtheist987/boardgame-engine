"""Standalone Provider v1 DEMO. Run with Python 3. No host or game imports."""
import json
import re
import sys

REF = ["DEMO:rules#1"]
PATH = [{"name": "kind", "ids": ["finish"]}]
INFO = dict(version=1, privacy="certified", capabilities=[], versions=dict(
    game="DEMO", gameBuild="demo-v1", providerBuild="demo-provider-v1",
    data="demo-data-v1", index="demo-index-v1", ledger="demo-ledger-v1",
    config="", storage="storage-v1", canon="canon-v1", rng="rng-v1"))
PLAY = dict(position="play", ver=1)
END = dict(position="terminal", ver=1)
GENESIS = dict(kind="genesis", ver=1, ruleRef=REF, audience=[], body={})
ENDED = dict(GENESIS, kind="ended", audience=["A"])
EVENT = dict(kind="ended", source="engine", fields={}, ruleRef=REF)
ALLOW = dict(namespace="event", kind="ended", fields={})
SCHEMA = dict(hello="", bye="", setup="config", decisions="state seat",
              expand="state seat key basis path cursor", apply="seat key action",
              reduce="state fact", observe="state seat", status="state seat",
              redact="fact seat", allow="namespace kind fields")
request_id = callback_id = 0


def require(ok):
    if not ok:
        raise ValueError()


def encode(obj):
    text = json.dumps(obj, ensure_ascii=False, sort_keys=True,
                      separators=(",", ":"), allow_nan=False)
    # canon-v1 uses long escapes for every control character. Match
    # escaped backslashes as a unit so literal backslashes stay literal.
    controls = dict(zip("bfnrt", (8, 12, 10, 13, 9)))

    def escape(match):
        char = match[0][1]
        return "\\u%04x" % controls[char] if char in controls else match[0]

    return re.sub(r"\\.", escape, text).encode("utf8")


def read():
    # This example expects the engine's canon-v1 output, including LF.
    line = sys.stdin.buffer.readline(8388610)
    obj = json.loads(line.decode("utf8"))
    require(len(line) <= 8388609 and encode(obj) + b"\n" == line)
    return obj


def send(**obj):
    sys.stdout.buffer.write(encode(obj) + b"\n")
    sys.stdout.buffer.flush()


def callback(parent, call, **args):
    global callback_id
    callback_id += 1
    send(cb=callback_id, parent=parent, call=call, args=args)
    if call == "emit":
        fact = args["fact"]
        request("reduce", fact)
        if fact == ENDED:
            request("redact", fact)
            request("allow", fact)
    reply = read()
    require(reply == dict(cb=callback_id, ok=True, ret=reply["ret"]))
    result = reply["ret"]
    require(set(result) == ({"state"} if call == "read" else set()))
    return result


class Denial(Exception):
    def __init__(self, code, slot=None, refs=REF):
        self.reject = dict(code=code, ruleRef=refs)
        if slot:
            self.reject["slot"] = slot


def game(op, a, tx):
    if op == "hello":
        return INFO
    if op == "bye":
        return {}
    if op == "setup":
        cfg = a["config"]
        require(set(cfg) == {"scenario", "seats", "variants"})
        for field, want in dict(scenario="single", seats=["A"], variants={}).items():
            if cfg[field] != want:
                raise Denial("INVALID_CONFIG", field)
        return tx("emit", fact=GENESIS)
    if op == "reduce":
        if a["state"] is None and a["fact"] == GENESIS:
            return dict(state=PLAY)
        require(a["state"] == PLAY and a["fact"] == ENDED)
        return dict(state=END)
    if op == "redact":
        require(a["fact"] in (GENESIS, ENDED))
        return dict(event=EVENT if a["seat"] == "A" and a["fact"] == ENDED else None)
    if op == "allow":
        return dict(allowed=a == ALLOW)
    seat = a["seat"]
    if op == "apply":
        if (tx("read")["state"] != PLAY or seat != "A" or a["key"] != "finish"
                or a["action"] != dict(kind="finish", path=PATH)):
            raise Denial("ILLEGAL_ACTION", "kind")
        return tx("emit", fact=ENDED)
    require(a["state"] in (PLAY, END))
    play = a["state"] == PLAY
    if op == "status":
        require(seat == "A")
        return dict(Where=["play"] if play else [], WaitingOn=[],
                    Terminal=not play, Amend=False, Shared="")
    if op == "observe":
        return dict(entities=[], panels=[], zones=[], tracks=[], prompts=[])
    if op == "decisions":
        d = dict(Key="finish", Context="play", Join="ordered",
                 Tags=["forced"], RuleRef=REF, Window=None)
        return dict(decisions=[d] if play and seat == "A" else [])
    require(op == "expand")
    if not play or seat != "A" or a["key"] != "finish" or a["path"]:
        raise Denial("ILLEGAL_PREFIX", "kind")
    if a["cursor"] is not None:
        raise Denial("BAD_CURSOR", refs=["BGE:wire#cursor"])
    return dict(slot=dict(name="kind", kind="enum", ruleRef=REF),
                options=[dict(id="finish", label="Finish", leaf=True, path=PATH)],
                total=1, cursor=None, completeness="exact")


def request(expected=None, fact=None):
    global request_id
    msg = read()
    request_id += 1
    ident = request_id  # nested requests advance the stream counter
    op, args = msg["op"], msg["args"]
    require(msg == dict(id=ident, op=op, args=args))
    require(set(args) == set(SCHEMA[op].split()))
    require((ident == 1) == (op == "hello"))
    if expected:
        require(op == expected)
        if op == "allow":
            require(args == ALLOW)
        else:
            require(args["fact"] == fact)
            if op == "redact":
                require(args["seat"] == "A")
    try:
        tx = None
        if op in ("setup", "apply"):
            def tx(call, **fields):
                return callback(ident, call, **fields)
        send(id=ident, ok=True, ret=game(op, args, tx))
    except Denial as exc:
        send(id=ident, ok=False, reject=exc.reject)
    return op


if __name__ == "__main__":
    try:
        while request() != "bye":
            pass
    except Exception:
        sys.exit(1)
