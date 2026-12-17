"""Python판 mongodbtop의 출력을 기준 데이터로 기록한다 (pymongo 필요).

    python tools/mongo_golden.py synthetic      → internal/mongo/testdata/*.json
    python tools/mongo_golden.py OUT.json URI   → 실서버 응답

명령별 응답을 BSON 그대로(base64) 저장하고, Python판이 그것으로 만든 표·헤더·화면·상세 텍스트를 함께 저장한다.
Go 테스트(golden_test.go)는 같은 명령에 같은 BSON을 돌려주고 결과가 같은지 본다 (명령이 다르면 실패한다).
실서버 기록에는 호스트 이름과 실행된 명령이 그대로 들어가므로 저장소에 넣지 않는다.
비교하려면 MONGODBTOP_GOLDEN=OUT.json go test ./internal/mongo -run Golden

Python판 소스가 이 저장소 옆에 있어야 한다: git clone https://github.com/bylee5/mongodbtop"""
import base64
import datetime as dt
import json
import pathlib
import sys
import time
import uuid

from bson import Binary, Code, Decimal128, Int64, MaxKey, MinKey, ObjectId, Regex, Timestamp, decode, encode
from bson.codec_options import CodecOptions
from pymongo.errors import OperationFailure

ROOT = pathlib.Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT.parent / "mongodbtop"))
from mongodbtop import views  # noqa: E402
from mongodbtop.app import App, Detail, Help, Picker  # noqa: E402
from mongodbtop.collector import Collector, ConnectOpts, connect  # noqa: E402
from mongodbtop.model import Mode  # noqa: E402
from mongodbtop.ui import Buffer, UiState, draw  # noqa: E402
from mongodbtop.util import compact, pretty  # noqa: E402

UTC = CodecOptions(tz_aware=True)


class DB:
    def __init__(self, client, name):
        self.client, self.name = client, name

    def command(self, cmd):
        return self.client.answer(self.name, {cmd: 1} if isinstance(cmd, str) else cmd)

    def aggregate(self, pipeline):
        return self.client.answer(self.name, {"aggregate": 1, "pipeline": pipeline, "cursor": {}})["docs"]

    def __getitem__(self, coll):
        return Coll(self, coll)


class Coll:
    def __init__(self, db, name):
        self.db, self.name = db, name

    def find_one(self, _, projection, sort):
        docs = self.db.client.answer(self.db.name, {"find": self.name, "projection": projection, "sort": dict(sort), "limit": 1,
                                                    "singleBatch": True})["docs"]
        return docs[0] if docs else None


class Client:
    """명령과 응답을 기록하는 클라이언트. source(db, cmd)는 문서를 주거나 예외를 낸다."""

    def __init__(self, source):
        self.source, self.recorded = source, {}

    def __getitem__(self, name):
        return DB(self, name)

    admin = property(lambda self: self["admin"])
    local = property(lambda self: self["local"])

    def answer(self, db, cmd):
        key = db + " " + compact(cmd)
        try:
            raw = encode(self.source(db, cmd))
        except OperationFailure as e:
            self.recorded[key] = {"code": e.code, "name": (e.details or {}).get("codeName", ""), "error": (e.details or {}).get("errmsg") or str(e)}
            raise
        self.recorded[key] = {"bson": base64.b64encode(raw).decode()}
        return decode(raw, UTC)  # 진짜 드라이버가 주는 타입으로


def record(name, source, out, rounds=3, pause=1.5, skip=""):
    """모든 모드를 rounds번 수집하면서 기록하고, 마지막에 모드별 화면을 만든다."""
    client = Client(source)
    c, app, steps, expect = Collector(client), App([name], Mode.QUERIES, 2.0, False), [], []

    def shoot(m):
        app.mode = m
        for idle in (False, True):
            app.show_idle, app.selected = idle, 0
            t = app.table()
            e = {"step": len(steps), "mode": m.key, "idle": idle, "title": t.title, "tsv": views.to_tsv(t, True),
                 "tones": [r.tone.value for r in t.rows],
                 "titles": [views.detail_title(r.detail) if r.detail else "" for r in t.rows],
                 "kills": [r.kill.kind + " " + compact(r.kill.value) if r.kill else "" for r in t.rows],
                 "details": [None if not r.detail else pretty(r.detail) for r in t.rows[:12]],
                 "header": views.overview_header(app.servers) if m is Mode.OVERVIEW else views.header(app.cur()), "screens": []}
            for w, h in ((200, 40), (90, 24), (30, 8)):
                buf = Buffer(w, h)
                draw(app, buf, UiState())
                e["screens"].append([w, h, buf.text()])
            expect.append(e)

    for rnd in range(rounds):
        for m in Mode:
            if m.key in skip:
                continue
            c._dbs_cache = None
            client.recorded.clear()
            snap = c.collect(m, True)
            app.servers[0].apply(snap)
            steps.append({"mode": m.key, "taken": snap.taken, "answers": dict(client.recorded)})
            if rnd == rounds - 1 or rnd == 0 and m in (Mode.TOP, Mode.COMMANDS):
                shoot(m)
        time.sleep(pause)
    app.mode, app.show_idle, popups = Mode.QUERIES, True, []
    for popup in (Help(), Picker()):
        app.input = popup
        buf = Buffer(120, 40)
        draw(app, buf, UiState())
        popups.append(buf.text())
    out.parent.mkdir(exist_ok=True)
    out.write_text(json.dumps({"name": name, "steps": steps, "expect": expect, "popups": popups}, ensure_ascii=False),
                   encoding="utf-8", newline="\n")
    print(out, len(steps), "steps")


# --- 합성 데이터 -------------------------------------------------------------

NOW = dt.datetime(2026, 3, 1, 12, 0, 0, 250000, tzinfo=dt.timezone.utc)
SID = Binary(uuid.UUID("0123456789abcdef0123456789abcdef").bytes, 4)
WEIRD = {"oid": ObjectId("65e1c0ffee65e1c0ffee65e1"), "bin": Binary(b"\x00\xffabc", 0), "uuid": SID, "user": Binary(b"\x01", 128),
         "date": NOW, "whole": NOW.replace(microsecond=0), "old": dt.datetime(1960, 1, 1, tzinfo=dt.timezone.utc), "ts": Timestamp(1772366400, 7),
         "dec": Decimal128("12.340"), "re": Regex("^a/b", "im"), "code": Code("function(){ return 1 }"), "min": MinKey(), "max": MaxKey(),
         "nan": float("nan"), "inf": float("inf"), "ninf": float("-inf"), "zero": 0.0, "nzero": -0.0, "third": 1 / 3, "big": 1e300, "e16": 1e16, "small": 1e-7,
         "long": Int64(2**63 - 1), "neg": -5, "yes": True, "nil": None, "empty": {}, "none": [], "nest": [[1, [2, {}]], {"a": []}],
         "text": "탭\t줄\r\n\"따옴표\" \\ \x01\x7f </script> 😀\u2028", "": "빈 키", "키 \"1\"": 1}


def fail(code, name, msg):
    raise OperationFailure(msg, code, {"ok": 0.0, "errmsg": msg, "code": code, "codeName": name})


class Fake:
    """서버 대신 정해진 문서를 돌려준다. n은 serverStatus 횟수로, 누적값이 이만큼씩 늘어난다."""
    process, repl, pressure = "mongod", {"setName": "rs0", "isWritablePrimary": True, "secondary": False}, 1

    def __init__(self):
        self.n = 0

    def status(self):
        self.n += 1
        n = self.n
        ops = {k: 10 ** i * (n + 3) for i, k in enumerate(("insert", "query", "update", "delete", "getmore", "command"))}
        cache = {"bytes currently in the cache": 97 * 2**20 * self.pressure, "maximum bytes configured": 256 * 2**20,
                 "tracked dirty bytes in the cache": Int64(9 * 2**20 * self.pressure), "pages currently held in the cache": 12345,
                 "bytes read into cache": Int64(5 * 2**30 + 123456 * n), "bytes written from cache": 777 * n, "pages read into cache": 31 * n,
                 "pages written from cache": 5 * n, "pages requested from the cache": 99999 * n, "unmodified pages evicted": 0,
                 "modified pages evicted": 3, "pages evicted by application threads": (self.pressure - 1) * n,
                 "eviction worker thread evicting pages": 12 * n}
        s = {"host": "db1:27017", "version": "8.0.4", "process": self.process, "pid": Int64(4242), "uptime": 190061.0 + 2 * n,
             "uptimeMillis": Int64(190061000 + 1700 * n), "localTime": NOW,
             "asserts": {"regular": 0, "warning": 0, "msg": 0, "user": 4 * n, "tripwire": 9 * n, "rollovers": 0},
             "connections": {"current": 33, "available": 51167, "totalCreated": 100 + n, "active": 5},
             "extra_info": {"note": "fields vary by platform", "page_faults": 7 * n},
             "globalLock": {"currentQueue": {"total": 0, "readers": 0, "writers": self.pressure - 1}, "activeClients": {"total": 0, "readers": 2, "writers": 1}},
             "network": {"bytesIn": Int64(2 ** 31 + 40000 * n), "bytesOut": Int64(9999999 * n), "numRequests": Int64(321 * n)},
             "opLatencies": {"reads": {"latency": Int64(123456 * n), "ops": Int64(77 * n)}, "writes": {"latency": Int64(9 * n), "ops": Int64(2 * n)},
                             "commands": {"latency": Int64(5), "ops": Int64(5)}},
             "opcounters": ops, "opcountersRepl": {**ops, "insert": 9 * n},
             "storageEngine": {"name": "wiredTiger", "supportsCommittedReads": True},
             "transactions": {"currentActive": Int64(1), "currentInactive": Int64(2), "currentOpen": Int64(3), "totalCommitted": Int64(40 * n), "totalAborted": Int64(n)},
             "mem": {"bits": 64, "resident": 345, "virtual": 2900},
             "metrics": {"commands": {"<UNKNOWN>": Int64(0), "find": {"failed": Int64(n), "total": Int64(100 * n)}, "aggregate": {"failed": Int64(2), "total": Int64(17)},
                                      "update": {"arrayFilters": Int64(0), "failed": Int64(0), "total": Int64(50 + n)}, "ping": {"failed": Int64(0), "total": Int64(0)},
                                      "isMaster": {"failed": Int64(0), "total": Int64(17)}, "nested": {"sub": {"total": Int64(1)}},
                                      **({"late": {"failed": Int64(0), "total": Int64(1000)}} if n > 20 else {})},
                         "document": {"deleted": Int64(n), "inserted": Int64(3 * n), "returned": Int64(1234 * n), "updated": Int64(0)},
                         "queryExecutor": {"scanned": Int64(88 * n), "scannedObjects": Int64(45678 * n)}},
             "wiredTiger": {"cache": cache, "transaction": {"transaction checkpoint currently running": self.pressure - 1,
                                                            "transaction checkpoint most recent time (msecs)": 123},
                            "concurrentTransactions": {"write": {"out": 128, "available": 0, "totalTickets": 128}, "read": {"out": 1, "totalTickets": 128}}},
             "weird": WEIRD, "ok": 1.0}
        if self.pressure == 1:
            s["queues"] = {"execution": {"read": {"out": 3, "totalTickets": 12}, "write": {"out": 0, "totalTickets": 12}}}
        if self.repl:
            s["repl"] = self.repl
        return s

    def ops(self, cmd):
        def op(i, **kw):
            return {"type": "op", "host": "db1:27017", "desc": f"conn{i}", "connectionId": i, "client": f"10.0.0.5:{50000 + i}", "appName": "api", "active": True,
                    "opid": i, "secs_running": Int64(1), "microsecs_running": Int64(1234567 * (i % 7)), "op": "query", "ns": "shop.orders",
                    "command": {"find": "orders", "filter": {"상태": "A", "at": NOW, "_id": WEIRD["oid"]}, "lsid": {"id": SID}, "$db": "shop"},
                    "numYields": i % 5, "locks": {}, "waitingForLock": False, "waitingForFlowControl": False, **kw}
        lsid = {"id": SID, "uid": Binary(b"\x22" * 32, 0)}
        def txn(i, secs, **kw):
            return op(i, lsid=lsid, transaction={"parameters": {"txnNumber": Int64(i), "autocommit": False, "readConcern": {"level": "snapshot"}},
                                                 "startWallClockTime": "2026-03-01T12:00:00.000+00:00", "timeOpenMicros": Int64(secs * 1000000),
                                                 "timeActiveMicros": Int64(1500), "timeInactiveMicros": Int64(secs * 999000)}, **kw)
        everything = [
            op(1), op(2, effectiveUsers=[{"user": "app", "db": "admin"}, {"user": "모니터", "db": "shop"}, "x"], planSummary="IXSCAN { a: 1 }"),
            op(3, secs_running=Int64(45), microsecs_running=Int64(45_000_000), planSummary="COLLSCAN"),
            op(4, op="getmore", command={"getMore": Int64(99), "collection": "c"}, cursor={"cursorId": Int64(99), "originatingCommand": {"aggregate": "c", "pipeline": [{"$match": {"a": Regex("^x", "i")}}], "$db": "shop"}}),
            op(5, op="getmore", ns="local.oplog.rs", command={"getMore": Int64(1)}), op(6, appName="mongodbtop"),
            op(7, waitingForLock=True, locks={"ReplicationStateTransition": "w", "Global": "w", "Collection": "W"}, op="update"),
            op(8, waitingForLatch={"timestamp": NOW, "captureName": "ReplicationCoordinatorImpl::_mutex"}, secs_running=Int64(1)),
            op(9, waitingForFlowControl=True, microsecs_running=Int64(4_999_999)), op(10, command={"hello": 1, "maxAwaitTimeMS": Int64(10000)}, op="command"),
            op(11, command={"insert": "big", "documents": [{"k": "값" * 900}]}, op="insert"),
            {"type": "op", "host": "db1:27017", "desc": "Checkpointer", "active": True, "opid": 12, "op": "none", "ns": "", "command": {}, "secs_running": Int64(60)},
            {"type": "op", "desc": "JournalFlusher", "active": True, "opid": "shard01:13", "op": "none", "ns": "", "client_s": "10.9.9.9:1", "msg": "flushing\tnow"},
            {"type": "idleSession", "host": "db1:27017", "active": False, "lsid": {"id": SID}, "client": "10.0.0.7:1"},
            {"type": "op", "active": False, "opid": Int64(2**40), "desc": "conn77", "client": "[::1]:5", "secs_running": 3.5, "op": "", "command": {"q": 1}},
            txn(21, 2), txn(22, 7, active=False), {k: v for k, v in txn(23, 31, client="").items() if k not in ("lsid", "opid")}, txn(24, 400, ns="")]
        everything[-1].pop("lsid")
        match = cmd["pipeline"][1]["$match"] if len(cmd["pipeline"]) > 1 else None
        if match and "$or" in match:
            everything = [o for o in everything if o.get("waitingForLock") or "waitingForLatch" in o or o.get("waitingForFlowControl")]
        elif match:
            everything = [o for o in everything if "transaction" in o]
        return {"docs": everything}

    def members(self):
        def m(i, state, name, at, **kw):
            return {"_id": i, "name": f"db{i}:27017", "health": 1.0, "state": state, "stateStr": name, "uptime": 190000 + i, **({"optimeDate": at} if at else {}), **kw}
        return {"set": "rs0", "date": NOW, "myState": 1, "members": [
            m(1, 1, "PRIMARY", NOW, self=True, infoMessage="", electionTime=Timestamp(1772300000, 1)),
            m(2, 2, "SECONDARY", NOW - dt.timedelta(seconds=3), pingMs=Int64(2), syncSourceHost="db1:27017", lastHeartbeatMessage=""),
            m(3, 2, "SECONDARY", NOW - dt.timedelta(seconds=4000), pingMs=Int64(0), syncingTo="db2:27017"), m(4, 7, "ARBITER", None),
            {**m(5, 8, "(not reachable/healthy)", dt.datetime(1970, 1, 1, tzinfo=dt.timezone.utc), lastHeartbeatMessage="Error connecting to db5:27017 :: caused by :: refused"), "health": 0.0}], "ok": 1.0}

    def top(self):
        n = self.n
        def ns(t, r, w):
            return {"total": {"time": Int64(t * n), "count": (r + w) * n}, "readLock": {"time": t * n // 2, "count": r * n}, "writeLock": {"time": t * n // 3, "count": w * n},
                    "queries": {"time": 1, "count": r * n}, "getmore": {"time": 0, "count": 1}, "insert": {"time": 0, "count": w * n}, "update": {"time": 0, "count": 5},
                    "remove": {"time": 0, "count": 5}, "commands": {"time": 5, "count": 2 * n}}
        return {"totals": {"note": "all times in microseconds", "shop.orders": ns(90000, 500, 20), "shop.주문": ns(900, 3, 0), "admin.system.version": ns(0, 0, 0),
                           "local.oplog.rs": ns(900, 0, 1), "": ns(0, 0, 0), **({"shop.new": ns(100, 1, 1)} if n > 20 else {})}, "ok": 1.0}

    def dbstats(self, db):
        if db == "secret":
            fail(13, "Unauthorized", "not authorized on secret to execute command { dbStats: 1 }")
        k = len(db)
        return {"db": db, "collections": Int64(k), "views": Int64(0), "objects": Int64(10 ** k), "avgObjSize": 1234.5678 * k, "dataSize": 1e6 * k, "storageSize": 5e8 * k,
                "indexes": Int64(2 * k), "indexSize": 40960.0, "totalSize": 5e8 * k + 40960, "scaleFactor": 1.0, "fsUsedSize": 1.5e11, "ok": 1.0}

    def oplog(self, order):
        return {"docs": [{"ts": Timestamp(1772366400 - (90000 if order == 1 else 0), 1)}]}

    def __call__(self, db, cmd):
        name = next(iter(cmd))
        if name == "dbStats":
            return self.dbstats(db)
        return {"serverStatus": self.status, "aggregate": lambda: self.ops(cmd), "replSetGetStatus": self.members, "top": self.top,
                "listDatabases": lambda: {"databases": [{"name": x} for x in ("admin", "config", "shop", "secret", "한글디비")] + [{"x": 1}], "ok": 1.0},
                "find": lambda: self.oplog(cmd["sort"]["$natural"])}[name]()


class Standalone(Fake):
    """압박을 받는 4.4 단독 서버: queues가 없고, 복제가 없다."""
    repl, pressure = None, 3

    def members(self):
        fail(76, "NoReplicationEnabled", "not running with --replSet")


class Secondary(Fake):
    """프라이머리가 없는 레플리카셋의 세컨더리. oplog는 읽을 수 없다."""
    repl = {"setName": "rs0", "ismaster": False, "secondary": True}

    def members(self):
        d = super().members()
        d["members"][0].update(state=2, stateStr="SECONDARY", optimeDate=NOW - dt.timedelta(seconds=25))
        return d

    def oplog(self, order):
        fail(13, "Unauthorized", "not authorized on local")


class Mongos(Fake):
    process, repl = "C:\\mongo\\mongos.exe", None

    def status(self):
        return {k: v for k, v in super().status().items() if k not in ("wiredTiger", "storageEngine", "queues", "globalLock", "opcountersRepl")}

    def members(self):
        fail(59, "", "no such command: 'replSetGetStatus'")


if sys.argv[1:] == ["synthetic"]:
    for name, fake, skip in (("primary", Fake, ""), ("standalone", Standalone, ""), ("secondary", Secondary, ""), ("mongos", Mongos, "O")):
        record(name, fake(), ROOT / "internal" / "mongo" / "testdata" / f"{name}.json", pause=0, skip=skip)
else:
    out, uri = sys.argv[1:]
    label, client = connect(uri, ConnectOpts())

    def source(db, cmd):
        if "aggregate" in cmd:
            return {"docs": list(client[db].aggregate(cmd["pipeline"]))}
        if "find" in cmd:
            return {"docs": [client[db][cmd["find"]].find_one({}, cmd["projection"], sort=list(cmd["sort"].items()))]}
        return client[db].command(cmd)

    record(label, source, pathlib.Path(out))
