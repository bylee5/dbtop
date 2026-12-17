"""Python판 mssqltop의 출력을 기준 데이터로 기록한다.

    python tools/mssql_golden.py synthetic                  → internal/mssql/testdata/*.json
    python tools/mssql_golden.py OUT.json SERVER [USER PW]  → 실서버 응답 (기본은 Windows 인증)

서버가 돌려준 원본 행과, Python판이 그 행으로 만든 표·헤더·화면·상세 텍스트를 함께 저장한다.
Go 테스트(golden_test.go)는 같은 행을 넣어 같은 결과가 나오는지 본다.
실서버 기록에는 호스트 이름과 실행된 SQL이 그대로 들어가므로 저장소에 넣지 않는다.
비교하려면 MSSQLTOP_GOLDEN=OUT.json go test ./internal/mssql -run Golden

Python판 소스가 이 저장소 옆에 있어야 한다: git clone https://github.com/bylee5/mssqltop"""
import datetime as dt
import decimal
import json
import pathlib
import sys
import time

ROOT = pathlib.Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT.parent / "mssqltop"))
from mssqltop import collector, views  # noqa: E402
from mssqltop.app import App, Help, Picker  # noqa: E402
from mssqltop.collector import CollectError, Collector, ConnectOpts  # noqa: E402
from mssqltop.metrics import ALL_COUNTERS, RATE_COUNTERS  # noqa: E402
from mssqltop.model import Mode  # noqa: E402
from mssqltop.ui import Buffer, UiState, draw  # noqa: E402
from mssqltop.util import pretty  # noqa: E402


def enc(v):
    if v is None:
        return None
    if isinstance(v, bool):
        return ["b", v]
    if isinstance(v, int):
        return ["i", v]
    if isinstance(v, float):
        return ["f", v]
    if isinstance(v, decimal.Decimal):
        return ["d", float(v)]
    if isinstance(v, str):
        return ["s", v]
    if isinstance(v, dt.datetime):
        return ["t", v.isoformat()]
    if isinstance(v, (bytes, bytearray)):
        return ["x", bytes(v).hex()]
    raise TypeError(type(v))


def enc_rows(rows):
    return [[[k, enc(x)] for k, x in r.items()] for r in rows]


def record(name, c, out, rounds=3, pause=1.5, before=lambda rnd: None):
    """모든 모드를 rounds번 수집하면서 원본 행을 기록하고, 모드별 화면을 만든다."""
    recorded = {}
    real_query, real_sets = c._query, collector.result_sets

    def query(sql, what, *params):
        try:
            rows = real_query(sql, what, *params)
        except CollectError as e:
            recorded[what] = [[[["error", ["s", str(e)]]]]]
            raise
        recorded[what] = [enc_rows(rows)]
        return rows

    def result_sets(cur):
        sets = real_sets(cur)
        recorded["status query"] = [enc_rows(s) for s in sets]
        return sets

    c._query, collector.result_sets = query, result_sets
    app, steps = App([name], Mode.QUERIES, 2.0, False), []
    for rnd in range(rounds):
        before(rnd)
        for m in Mode:
            c._queries_at, c._dbs_cache, c._backups_cache = -1e9, None, None
            recorded.clear()
            snap = c.collect(m, True)
            app.servers[0].apply(snap)
            steps.append({"mode": m.key, "taken": snap.taken, "sets": dict(recorded)})
        time.sleep(pause)
    collector.result_sets = real_sets
    expect = []
    for m in Mode:
        app.mode = m
        for idle in (False, True):
            app.show_idle, app.selected = idle, 0
            t = app.table()
            e = {"mode": m.key, "idle": idle, "title": t.title, "tsv": views.to_tsv(t, True),
                 "tones": [r.tone.value for r in t.rows], "titles": [r.title for r in t.rows],
                 "kills": [r.kill.spid if r.kill else 0 for r in t.rows],
                 "details": [None if r.detail is None else pretty(r.detail) for r in t.rows[:8]],
                 "header": views.overview_header(app.servers) if m is Mode.OVERVIEW else views.header(app.cur()),
                 "screens": []}
            for w, h in ((200, 40), (90, 24), (30, 8)):
                buf = Buffer(w, h)
                draw(app, buf, UiState())
                e["screens"].append([w, h, buf.text()])
            expect.append(e)
    app.mode, popups = Mode.QUERIES, []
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

NOW = dt.datetime(2026, 3, 1, 12, 0, 0, 123456)
START = dt.datetime(2026, 2, 20, 3, 4, 5, 670000)
SQL = "SELECT\to.id,  N'한글 값 │'\r\n  FROM dbo.orders AS o\r\n WHERE o.state = @s"


class Fake(Collector):
    """서버 대신 정해진 행을 돌려준다. n은 수집 횟수로, 누적값이 이만큼씩 늘어난다."""

    def __init__(self, healthy):
        super().__init__(ConnectOpts(server="sql1"))
        self.n, self.healthy = 0, healthy

    def conn(self):
        return self

    def cursor(self):
        return self

    def execute(self, sql, *params):
        self.n += 1

    def now(self):
        return NOW + dt.timedelta(milliseconds=1700 * self.n)

    def status_sets(self):
        n, ok = self.n, self.healthy
        counters = []
        rates = set(RATE_COUNTERS.values())
        gauge = {"Page life expectancy": 5200 if ok else 45, "Buffer cache hit ratio": 997 if ok else 900,
                 "Buffer cache hit ratio base": 1000, "Memory Grants Pending": 0 if ok else 3,
                 "Longest Transaction Running Time": 2 if ok else 75, "Total Server Memory (KB)": 3500000,
                 "Target Server Memory (KB)": 4194304}
        for i, key in enumerate(ALL_COUNTERS):
            obj, name = key.split("/", 1)
            v = 10 ** (i % 7) * (n + 3) if key in rates else gauge.get(name, 1234 * (i + 1))
            counters.append({"o": ("SQLServer:" if ok else "MSSQL$INST1:") + obj, "c": name, "i": "", "v": v})
        waits = [("LCK_M_X", 17, 5003.0, 9), ("PAGEIOLATCH_SH", 101, 220, 13), ("WRITELOG", 55, 31, 7), ("CXPACKET", 3, 9, 1),
                 ("SOS_SCHEDULER_YIELD", 900, 45, 44), ("ASYNC_NETWORK_IO", 5, 0, 0), ("LAZYWRITER_SLEEP", 2, 1000, 1),
                 ("SLEEP_CUSTOM", 1, 50, 0), ("PREEMPTIVE_XE_FOO", 1, 2, 0), ("PREEMPTIVE_OS_WRITEFILE", 4, 8, 0),
                 ("RESOURCE_SEMAPHORE", 0, 0, 0), ("HADR_SYNC_COMMIT", 11, 19, 2), ("LATCH_EX", 6, 6, 1), ("ZZZ_NEW", 1, 6, 1)]
        rows = [{"wait_type": w, "waiting_tasks_count": 1000 + a * n, "wait_time_ms": int(9000 + b * n),
                 "signal_wait_time_ms": 100 + c * n} for w, a, b, c in waits if w != "ZZZ_NEW" or n > 30]
        return [
            [{"host": "SQL1", "machine": "SQL1", "version": "16.0.4105.2" if ok else "99.1", "level": "RTM",
              "edition": "Enterprise Edition (64-bit)" if ok else "Developer", "hadr": 1 if ok else 0, "now": self.now(),
              "ms_ticks": 10_000_000 + 1700 * n, "start_time": START, "cpu_count": 16, "physical_memory_kb": 67108864,
              "committed_kb": 3500000, "committed_target_kb": 4194304}],
            counters,
            [{"user": 42, "active": 7, "blocked": 0 if ok else 4, "open_tran": 3, "runnable": 2, "workers": 120, "pending_io": 1}],
            [{"reads": decimal.Decimal(5000 + 200 * n), "bytes_read": decimal.Decimal(8192 * (5000 + 333 * n)),
              "stall_read_ms": decimal.Decimal(900 + 777 * n), "writes": decimal.Decimal(100), "bytes_written": decimal.Decimal(4096 * n),
              "stall_write_ms": decimal.Decimal(50 * n)}],
            [{"process_kb": 3700000, "util_pct": 91, "sys_total_kb": 67108864, "sys_avail_kb": 20971520,
              "sys_state": "Available physical memory is high" if ok else "Available physical memory is low"}],
            [{"sql": 37, "idle": 50}] if ok else [],
            [{"role": "PRIMARY", "ag": "ag_shop"}] if ok else [],
            rows,
        ]

    def session(self, spid, **kw):
        active = kw.pop("active", True)
        r = {"session_id": spid, "request_id": 0 if active else None, "req_status": "running" if active else None,
             "sess_status": "running" if active else "sleeping", "command": "SELECT" if active else None, "db": "shop",
             "login_name": "app", "host_name": "web-01", "program_name": "Shop API", "client_net_address": "10.0.0.5",
             "start_time": NOW if active else None, "elapsed_ms": 1500 if active else None, "req_cpu_time": 1234 if active else None,
             "req_logical_reads": 98765 if active else None, "sess_cpu_time": 777, "sess_logical_reads": 1234567, "wait_type": None,
             "wait_time": 0 if active else None, "wait_resource": "" if active else None, "blocking_session_id": 0 if active else None,
             "open_tran": 0, "isolation": 2, "is_user_process": True, "last_request_end_time": NOW - dt.timedelta(minutes=7),
             "now": self.now(), "lock_mode": None, "lock_resource_type": None, "object_name": None, "statement": SQL, "batch_text": SQL}
        r.update(kw)
        return r

    def rows(self, what):
        n, ok, now = self.n, self.healthy, self.now()
        if what == "sessions query":
            if ok:
                return [self.session(51), self.session(52, elapsed_ms=45000, statement=None), self.session(53, active=False, open_tran=1),
                        self.session(9, is_user_process=False, command="LAZY WRITER", statement=None, batch_text=None, login_name="sa"),
                        self.session(54, wait_type="BROKER_RECEIVE_WAITFOR", wait_time=90000, command="WAITFOR"),
                        self.session(55, program_name="mssqltop"), self.session(56, percent_complete=33.25, command="BACKUP DATABASE"),
                        self.session(57, statement="SELECT " + "x, " * 1500, login_name="아주긴로그인이름입니다정말로", host_name=None)]
            lock = {"wait_type": "LCK_M_X", "wait_resource": "KEY: 7:72057594043170816 (8194443284a0)", "lock_mode": "X",
                    "lock_resource_type": "KEY", "req_status": "suspended", "command": "UPDATE"}
            return [self.session(74, blocking_session_id=73, wait_time=8200, **lock), self.session(73, active=False, open_tran=1),
                    self.session(75, blocking_session_id=74, wait_time=3000, **lock), self.session(76, blocking_session_id=74, wait_time=4000, **lock),
                    self.session(77, blocking_session_id=73, wait_time=12345, **lock), self.session(80, blocking_session_id=81, wait_time=10, **lock),
                    self.session(81, blocking_session_id=80, wait_time=20, **lock), self.session(90, blocking_session_id=-2, wait_time=5, **lock),
                    self.session(91, blocking_session_id=91, wait_time=5, wait_type="CXPACKET"), self.session(75, blocking_session_id=74, wait_time=1, **lock),
                    self.session(92, blocking_session_id=90, wait_time=7, **lock)]
        if what == "transactions query":
            def txn(spid, secs, active, **kw):
                r = {"session_id": spid, "transaction_id": 100000 + spid, "name": "user_transaction",
                     "transaction_begin_time": now - dt.timedelta(seconds=secs), "transaction_type": 1, "transaction_state": 2,
                     "is_user_transaction": True, "login_name": "app", "host_name": "web-01", "program_name": "Shop API",
                     "sess_status": "sleeping", "last_request_end_time": now - dt.timedelta(seconds=secs / 2),
                     "request_id": 0 if active else None, "isolation": 4, "now": now, "log_bytes": decimal.Decimal(123456),
                     "dbs": "shop,tempdb", "statement": SQL}
                r.update(kw)
                return r
            return [txn(61, 2, True), txn(62, 8.5, False), txn(63, 4000, False, isolation=9, transaction_state=42, log_bytes=None, dbs=None),
                    txn(64, 5, False, program_name="mssqltop"), txn(65, -3, False, transaction_begin_time=None)] if ok else []
        if what == "file stats query":
            return [{"database_id": d, "file_id": f, "db": db, "file_name": name, "type_desc": kind, "physical_name": path,
                     "size_bytes": 1 << (28 + d), "num_of_reads": 1000 + r * n, "num_of_bytes_read": 8192 * (1000 + r * n),
                     "io_stall_read_ms": 5000 + r * n * lat, "num_of_writes": w * n, "num_of_bytes_written": 4096 * w * n,
                     "io_stall_write_ms": w * n * lat}
                    for d, f, db, name, kind, path, r, w, lat in (
                        (5, 1, "shop", "shop", "ROWS", "E:\\data\\shop.mdf", 10, 2, 3), (5, 2, "shop", "shop_log", "LOG", "F:\\log\\shop.ldf", 0, 9, 30),
                        (6, 1, "dw", "dw", "ROWS", "E:\\data\\dw.mdf", 7, 0, 250), (6, 2, "dw", "dw_log", "LOG", "F:\\log\\dw.ldf", 0, 0, 1),
                        (2, 1, "tempdb", "tempdev", "ROWS", "T:\\tempdb.mdf", 0, 0, 0), (2, 3, None, "temp2", "ROWS", "T:\\tempdb2.mdf", 0, 0, 0))]
        if what == "query stats":
            return [{"query_hash": f"0x{i:016X}", "execs": 100 * i + e * n, "cpu_us": 10 ** i + c * n, "elapsed_us": 10 ** i * 2 + c * n,
                     "logical_reads": 12345 * i, "logical_writes": i, "rows": None if i == 2 else 10 * n, "plans": i,
                     "last_exec": None if i == 3 else now - dt.timedelta(seconds=i * 40 - 60), "db": "shop" if i % 2 else None,
                     "statement": SQL, "plan_handle": "0x06000500"}
                    for i, e, c in ((1, 5, 900), (2, 0, 0), (3, 1, 999000), (4, 70, 2500000), (0, 0, 0), (9, 1, -5)) if i != 9 or n > 20]
        if what == "databases query":
            return [{"name": name, "database_id": i, "state_desc": state, "recovery_model_desc": rec, "compatibility_level": 160,
                     "log_reuse_wait_desc": wait, "is_read_only": i == 8, "create_date": dt.datetime(2025, 1, 2, 3, 4, 5),
                     "collation_name": None if state != "ONLINE" else "Korean_Wansung_CI_AS", "data_bytes": data, "log_bytes": log, "files": 2}
                    for i, (name, state, rec, wait, data, log) in enumerate((
                        ("master", "ONLINE", "SIMPLE", "NOTHING", 5 << 20, 2 << 20), ("shop", "ONLINE", "FULL", "LOG_BACKUP", 80 << 30, 10 << 30),
                        ("dw", "ONLINE", "BULK_LOGGED", "NOTHING", 900 << 30, 1 << 30), ("old", "RESTORING", "FULL", "NOTHING", 1 << 30, None),
                        ("주문", "ONLINE", "FULL", "ACTIVE_TRANSACTION", 1 << 30, 1 << 28)), 5)]
        if what == "DBCC SQLPERF":
            if not ok:
                raise CollectError("DBCC SQLPERF failed: User 'mon' does not have permission to run DBCC SQLPERF. (2571)")
            return [{"Database Name": d, "Log Size (MB)": 10.5, "Log Space Used (%)": p, "Status": 0}
                    for d, p in (("master", 12.345678), ("shop", 91.25), ("주문", 0.0))]
        if what == "backup history":
            if not ok:
                raise CollectError("backup history failed: The SELECT permission was denied on the object 'backupset'. (229)")
            return [{"database_name": "shop", "last_full": NOW - dt.timedelta(hours=20), "last_diff": None, "last_log": NOW - dt.timedelta(minutes=14)},
                    {"database_name": "dw", "last_full": NOW - dt.timedelta(days=9), "last_diff": NOW - dt.timedelta(days=1), "last_log": None}]
        if what == "availability group query":
            return [{"ag": "ag_shop", "replica_server_name": rep, "role_desc": role, "connected_state_desc": conn,
                     "synchronization_health_desc": health, "availability_mode_desc": mode, "failover_mode_desc": "AUTOMATIC", "db": "shop",
                     "synchronization_state_desc": sync, "is_suspended": susp, "is_local": rep == "SQL1", "log_send_queue_size": q,
                     "log_send_rate": 2048 if q else None, "redo_queue_size": q, "redo_rate": 512, "last_commit_time": commit}
                    for rep, role, conn, health, mode, sync, susp, q, commit in (
                        ("SQL1", "PRIMARY", "CONNECTED", "HEALTHY", "SYNCHRONOUS_COMMIT", "SYNCHRONIZED", False, None, NOW),
                        ("SQL2", "SECONDARY", "CONNECTED", "HEALTHY", "SYNCHRONOUS_COMMIT", "SYNCHRONIZED", False, 10, NOW - dt.timedelta(seconds=1.5)),
                        ("SQL3\\DR", "SECONDARY", "CONNECTED", "HEALTHY", "ASYNCHRONOUS_COMMIT", "SYNCHRONIZING", False, 500000, NOW - dt.timedelta(seconds=65)),
                        ("SQL4", "SECONDARY", "CONNECTED", "NOT_HEALTHY", "ASYNCHRONOUS_COMMIT", "NOT SYNCHRONIZING", True, 5, None),
                        ("SQL5", None, "DISCONNECTED", None, None, None, None, None, NOW + dt.timedelta(seconds=3)))]
        if what == "memory clerks":
            return [{"type": "MEMORYCLERK_SQLBUFFERPOOL", "kb": 2900000}, {"type": "CACHESTORE_SQLCP", "kb": 150000}, {"type": "USERSTORE_X", "kb": None}]
        raise KeyError(what)


def synthetic():
    for name, healthy in (("ag-primary", True), ("troubled", False)):
        c = Fake(healthy)
        c._query = lambda sql, what, *a, c=c: c.rows(what)
        real = collector.result_sets
        collector.result_sets = lambda cur: cur.status_sets()
        try:
            record(name, c, ROOT / "internal" / "mssql" / "testdata" / f"{name}.json", pause=0)
        finally:
            collector.result_sets = real


if sys.argv[1:] == ["synthetic"]:
    synthetic()
else:
    out, server, *auth = sys.argv[1:]
    record(server, Collector(ConnectOpts(server=server, user=auth[0] if auth else None, password=auth[1] if auth else None, trust_cert=True)),
           pathlib.Path(out))
