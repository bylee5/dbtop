"""Python판 mysqltop의 출력을 기준 데이터로 기록한다.

    python tools/mysql_golden.py synthetic                      → internal/mysql/testdata/*.json
    python tools/mysql_golden.py OUT.json HOST PORT USER PW     → 실서버 응답

커서 수준에서 SQL 문장별 원본 행과, Python판이 그 행으로 만든 표·헤더·화면·상세 텍스트를 저장한다.
Go 테스트(golden_test.go)는 같은 문장에 같은 행을 돌려주고 결과가 같은지 본다 (문장이 다르면 실패한다).
실서버 기록에는 호스트 이름과 실행된 SQL이 그대로 들어가므로 저장소에 넣지 않는다.
비교하려면 MYSQLTOP_GOLDEN=OUT.json go test ./internal/mysql -run Golden

Python판 소스가 이 저장소 옆에 있어야 한다: git clone https://github.com/bylee5/mysqltop"""
import datetime as dt
import decimal
import json
import pathlib
import re
import sys
import time

ROOT = pathlib.Path(__file__).resolve().parent.parent
PY = ROOT.parent / "mysqltop"
sys.path.insert(0, str(PY))
from mysqltop import metrics, views  # noqa: E402
from mysqltop.app import App, Help, Picker  # noqa: E402
from mysqltop.collector import Collector, ConnectOpts, open_connection  # noqa: E402
from mysqltop.model import Mode  # noqa: E402
from mysqltop.ui import Buffer, UiState, draw  # noqa: E402
from mysqltop.util import pretty  # noqa: E402


def enc(v):
    if v is None:
        return None
    if isinstance(v, int):  # JSON 숫자는 큰 정수의 정밀도를 잃는다. int64를 넘으면 Go 드라이버도 문자열로 준다
        return ["i" if v < 1 << 63 else "s", str(v)]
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


class Cursor:
    """실행한 문장과 결과를 기록하는 커서. source(sql)은 결과 집합들을 주거나 예외를 낸다."""

    def __init__(self, source, recorded):
        self.source, self.recorded, self.sets = source, recorded, []

    def __enter__(self):
        return self

    def __exit__(self, *a):
        pass

    def execute(self, sql, args=None):
        key = "".join(sql.split())  # 공백 차이는 무시한다
        try:
            self.sets = self.source(sql)
        except Exception as e:
            self.recorded[key] = {"code": e.args[0], "error": str(e.args[1])}
            raise
        self.recorded[key] = {"sets": [[[[k, enc(v)] for k, v in zip(names, r)] for r in rows] for names, rows in self.sets]}
        self.nextset_now()

    def nextset_now(self):
        names, self.rows = self.sets[0]
        self.description = [(k,) for k in names]

    def nextset(self):
        self.sets = self.sets[1:]
        if self.sets:
            self.nextset_now()
        return bool(self.sets)

    def fetchall(self):
        return self.rows


class Conn:
    def __init__(self, source):
        self.source, self.recorded = source, {}

    def cursor(self):
        return Cursor(self.source, self.recorded)

    def close(self):
        raise SystemExit("connection lost while recording")


def record(name, source, out, rounds=3, pause=1.5):
    """모든 모드를 rounds번 수집하면서 기록하고, 마지막에 모드별 화면을 만든다."""
    conn = Conn(source)
    c, app, steps = Collector(ConnectOpts(), conn), App([name], Mode.QUERIES, 2.0, False), []
    expect = []

    def shoot(m):
        app.mode = m
        for idle in (False, True):
            app.show_idle, app.selected = idle, 0
            t = app.table()
            e = {"step": len(steps), "mode": m.key, "idle": idle, "title": t.title, "tsv": views.to_tsv(t, True),
                 "tones": [r.tone.value for r in t.rows], "titles": [r.title for r in t.rows],
                 "kills": [r.kill or 0 for r in t.rows],
                 "details": [None if r.detail is None else r.detail if isinstance(r.detail, str) else pretty(r.detail) for r in t.rows[:12]],
                 "header": views.overview_header(app.servers) if m is Mode.OVERVIEW else views.header(app.cur()), "screens": []}
            for w, h in ((200, 40), (90, 24), (30, 8)):
                buf = Buffer(w, h)
                draw(app, buf, UiState())
                e["screens"].append([w, h, buf.text()])
            expect.append(e)

    for rnd in range(rounds):
        for m in Mode:
            c._digests_at, c._schemas = -1e9, None
            conn.recorded.clear()
            snap = c.collect(m, True)
            app.servers[0].apply(snap)
            steps.append({"mode": m.key, "taken": snap.taken, "sql": dict(conn.recorded)})
            if rnd == rounds - 1 or rnd == 0 and m in (Mode.WAITS, Mode.IO, Mode.DIGESTS):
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

NOW = dt.datetime(2026, 3, 1, 12, 0, 0)
SQL = "SELECT\to.id,  '한글 값 │'\r\n  FROM orders AS o\r\n WHERE o.state = 1"
PS = 10 ** 12


INNODB = """
-------------------------------------
INSERT BUFFER AND ADAPTIVE HASH INDEX
-------------------------------------
Ibuf: size 1, free list len 0, seg size 2, 0 merges
12.50 hash searches/s, 3.25 non-hash searches/s
---
LOG
---
Log sequence number          98765432100
Log buffer assigned up to    98765432100
Log flushed up to            98765430000
Last checkpoint at           98694432100
----------------------
BUFFER POOL AND MEMORY
----------------------
Total large memory allocated 0
--------------
ROW OPERATIONS
--------------
2 queries inside InnoDB, 1 queries in queue
----------------------------
END OF INNODB MONITOR OUTPUT
============================
"""


class SQLError(Exception):
    pass


def ago(secs):
    return NOW - dt.timedelta(seconds=secs)


def table(*rows):
    """dict 목록 → (컬럼 이름, 행)."""
    return [(list(rows[0]) if rows else [], [tuple(r.values()) for r in rows])]


class Fake:
    """서버 대신 정해진 행을 돌려준다. n은 상태 조회 횟수로, 누적값이 이만큼씩 늘어난다."""
    version, comment = "8.0.41", "MySQL Community Server - GPL"
    variables = {"version": "8.0.41", "hostname": "db1", "max_connections": "151", "innodb_buffer_pool_size": "134217728",
                 "innodb_flush_log_at_trx_commit": "1", "sync_binlog": "1", "innodb_redo_log_capacity": "104857600",
                 "innodb_buffer_pool_instances": "1", "performance_schema": "ON", "log_bin": "ON", "binlog_format": "ROW",
                 "gtid_mode": "ON", "server_id": "1", "server_uuid": "uuid-1", "read_only": "OFF", "super_read_only": "OFF",
                 "table_open_cache": "4000", "innodb_page_size": "16384", "innodb_log_file_size": "50331648", "innodb_log_files_in_group": "2"}
    deadlock = "deadlock_80.txt"
    replicas = 2
    gauges = {"Threads_connected": 33, "Threads_running": 4, "Threads_cached": 7, "Max_used_connections": 140, "Open_tables": 1234,
              "Innodb_buffer_pool_pages_total": 8192, "Innodb_buffer_pool_pages_free": 1024, "Innodb_buffer_pool_pages_dirty": 800,
              "Innodb_buffer_pool_pages_data": 7000, "Innodb_buffer_pool_pages_misc": 168, "Innodb_page_size": 16384,
              "Innodb_row_lock_current_waits": 0, "Innodb_row_lock_time_avg": 12, "Innodb_os_log_pending_writes": 1}

    def __init__(self):
        self.n = 0

    def denied(self, what="SELECT"):
        raise SQLError(1142, f"{what} command denied to user 'mon'@'%' for table 'x'")

    def status(self):
        self.n += 1
        n, st = self.n, {"Uptime": 100000 + 2 * self.n, "Ssl_cipher": "", "Innodb_have_atomic_builtins": "ON"}
        for i, v in enumerate(sorted({v for vs in metrics.RATE_STATUS.values() for v in vs})):
            st[v] = 10 ** (i % 7) * (n + 3)
        st.update(self.gauges, Com_show_status=5 * n, Com_stmt_reprepare=3, Com_never=0, Com_ping=77)
        return table({"ts": decimal.Decimal("1772366400.123456") + decimal.Decimal("1.7") * n, "now": NOW, "host": "db1", "port": 3306,
                      "version": self.version, "version_comment": self.comment, "my_id": 99, "replicas": self.replicas}) + table(
            *({"Variable_name": k, "Value": str(v)} for k, v in st.items()))

    def innodb_metrics(self):
        return table({"NAME": "trx_rseg_history_len", "COUNT": 123456, "STATUS": "enabled"},
                     {"NAME": "lock_deadlocks", "COUNT": self.n // 5, "STATUS": "enabled"},
                     {"NAME": "log_lsn_checkpoint_age", "COUNT": 70000000, "STATUS": "enabled"},
                     {"NAME": "lock_timeouts", "COUNT": 9, "STATUS": "disabled"})

    def processlist(self):
        def p(i, user="app", host="10.0.0.5:51234", db="shop", cmd="Query", secs=1, state="executing", info=SQL):
            return {"ID": i, "USER": user, "HOST": host, "DB": db, "COMMAND": cmd, "TIME": secs, "STATE": state, "INFO": info}
        return table(p(11), p(12, secs=45, info="SELECT " + "x, " * 1500), p(13, cmd="Sleep", secs=300, state="", info=None),
                     p(14, secs=12, state="updating"), p(15, secs=3, state="Waiting for table metadata lock", info="ALTER TABLE t ADD c INT"),
                     p(16, secs=2, state="Waiting for table metadata lock"), p(17, host="[fe80::1]:4000", secs=7, state="updating", db=None),
                     p(5, user="event_scheduler", host="localhost", db=None, cmd="Daemon", secs=99999, state="Waiting on empty queue", info=None),
                     p(6, user="system user", host="", db=None, cmd="Query", secs=50, state="Replica has read all relay log", info=None),
                     p(7, user="repl", host="10.0.0.9:3000", db=None, cmd="Binlog Dump GTID", secs=80000, info=None),
                     p(18, user="아주긴로그인이름입니다", host="localhost", secs=-1), p(99, user="mon", info="self"))

    def trx(self):
        def t(i, secs, state="RUNNING", locked=0, mod=0, wait=None, query=None):
            return {"trx_id": str(421000 + i), "trx_state": state, "trx_started": ago(secs), "trx_wait_started": wait, "trx_query": query,
                    "trx_mysql_thread_id": i, "trx_tables_locked": 1, "trx_rows_locked": locked, "trx_rows_modified": mod,
                    "trx_isolation_level": "REPEATABLE READ"}
        return [t(13, 320, locked=7, mod=3), t(14, 11, "LOCK WAIT", 1, wait=ago(9), query=SQL), t(17, 6, "LOCK WAIT", 1, wait=ago(4)),
                t(12, 44), t(11, 1), t(99, 1), t(0, 31, "ROLLING BACK", 5, 9)]

    def txns(self):
        names, rows = self.processlist()[0]
        ps = {r[0]: dict(zip(names, r)) for r in rows}
        out = []
        for t in self.trx():
            p = ps.get(t["trx_mysql_thread_id"], {})
            out.append({**t, **{k.lower(): p.get(k) for k in ("USER", "HOST", "DB", "COMMAND", "TIME", "INFO")}, "now": NOW})
        return table(*out)

    def lock_waits(self):
        def w(a, b, state, secs):
            return {"waiting_thread": a, "blocking_thread": b, "blocking_state": state, "wait_secs": secs, "lock_mode": "X,REC_NOT_GAP",
                    "lock_type": "RECORD", "object_schema": "shop", "object_name": "orders", "index_name": "PRIMARY", "lock_data": "42"}
        return table(w(14, 13, "RUNNING", 9), w(17, 14, "LOCK WAIT", 4), w(17, 13, "RUNNING", 4), w(17, 17, "RUNNING", 4))

    def mdl(self):
        def m(i, typ, st, secs):
            return {"object_schema": "shop", "object_name": "t", "lock_type": typ, "lock_status": st, "lock_duration": "TRANSACTION",
                    "processlist_id": i, "wait_secs": secs}
        return table(m(12, "SHARED_READ", "GRANTED", 45), m(15, "SHARED_UPGRADABLE", "GRANTED", 3), m(15, "EXCLUSIVE", "PENDING", 3),
                     m(16, "SHARED_READ", "PENDING", 2))

    def waits(self):
        n = self.n
        return table(*({"EVENT_NAME": e, "COUNT_STAR": 100 + a * n, "SUM_TIMER_WAIT": 5 * PS + b * 10 ** 9 * n} for e, a, b in (
            ("wait/io/file/innodb/innodb_data_file", 30, 250), ("wait/io/table/sql/handler", 900, 77), ("wait/lock/table/sql/handler", 2, 9),
            ("wait/synch/mutex/innodb/buf_pool_mutex", 0, 0), ("wait/io/socket/sql/client_connection", 11, 4000), ("idle2", 1, 1))))

    def files(self):
        n = self.n
        return table(*({"FILE_NAME": f, "EVENT_NAME": e, "COUNT_READ": 10 + r * n, "SUM_NUMBER_OF_BYTES_READ": 16384 * (10 + r * n),
                        "SUM_TIMER_READ": 10 ** 9 * r * n * lat, "COUNT_WRITE": w * n, "SUM_NUMBER_OF_BYTES_WRITE": 4096 * w * n,
                        "SUM_TIMER_WRITE": 10 ** 9 * w * n * lat, "COUNT_MISC": m * n, "SUM_TIMER_MISC": 5} for f, e, r, w, m, lat in (
            ("/var/lib/mysql/shop/orders.ibd", "wait/io/file/innodb/innodb_data_file", 9, 3, 0, 2),
            ("C:\\data\\ib_logfile0", "wait/io/file/innodb/innodb_log_file", 0, 20, 9, 31),
            ("/var/lib/mysql/binlog.000009", "wait/io/file/sql/binlog", 1, 1, 1, 150), ("ibtmp1", "wait/io/file/innodb/innodb_temp_file", 0, 0, 0, 1),
            ("/x/y/z/fsync_only", "wait/io/file/sql/misc", 0, 0, 4, 1))))

    def digests(self):
        n = self.n
        return table(*({"SCHEMA_NAME": db, "DIGEST": f"{i:064x}" if i else "ab", "DIGEST_TEXT": text, "COUNT_STAR": 100 + c * n,
                        "SUM_TIMER_WAIT": 10 ** 9 * (500 + t * n), "SUM_LOCK_TIME": 10 ** 7, "SUM_ERRORS": i % 2, "SUM_WARNINGS": 0,
                        "SUM_ROWS_AFFECTED": 0, "SUM_ROWS_SENT": 10 * n, "SUM_ROWS_EXAMINED": 10 ** (i + 1), "SUM_CREATED_TMP_DISK_TABLES": i,
                        "SUM_NO_INDEX_USED": 5 * (i % 3), "SUM_NO_GOOD_INDEX_USED": 0, "SUM_SORT_ROWS": 1, "FIRST_SEEN": ago(1e6),
                        "LAST_SEEN": ago(i * 40 - 20)} for i, (db, text, c, t) in enumerate((
            ("shop", "SELECT * FROM `orders` WHERE `id` = ?", 50, 900), ("shop", SQL, 3, 40000), (None, "SHOW GLOBAL STATUS", 4, 4),
            (None, "SELECT * FROM `information_schema` . `TABLES`", 1, 1), ("dw", "INSERT INTO `t` VALUES (?)", 0, 0),
            (None, "SET `autocommit` = ?", 1, 1), (None, "SELECT `UNIX_TIMESTAMP` ( NOW ( ? ) )", 1, 1), ("dw", None, 2, 2)))))

    def tables(self):
        rows = [("shop", "orders", "InnoDB", 120000, 5 << 30, 1 << 30, 7 << 20), ("shop", "주문상세", "InnoDB", 10, 16384, 0, 0),
                ("old", "log", "MyISAM", 9, 100, 1024, 0), ("old", "v", None, None, None, None, None), ("mysql", "user", "InnoDB", 5, 16384, 0, 0)]
        rows += [("big", f"t{i:03}", "InnoDB", i, i * 1000, 0, 0) for i in range(230)]
        return table(*(dict(zip(("TABLE_SCHEMA", "TABLE_NAME", "ENGINE", "TABLE_ROWS", "DATA_LENGTH", "INDEX_LENGTH", "DATA_FREE"), r)) for r in rows))

    def innodb(self):
        return table({"Type": "InnoDB", "Name": "", "Status": (ROOT / "internal" / "mysql" / "testdata" / self.deadlock).read_text(encoding="utf-8") + INNODB})

    def members(self):
        return table(*({"CHANNEL_NAME": "group_replication_applier", "MEMBER_ID": f"uuid-{i}", "MEMBER_HOST": f"db{i}", "MEMBER_PORT": 3306,
                        "MEMBER_STATE": st, "MEMBER_ROLE": role, "MEMBER_VERSION": v} for i, st, role, v in (
            (1, "ONLINE", "PRIMARY", "8.0.41"), (2, "ONLINE", "SECONDARY", "8.0.41"), (3, "RECOVERING", "SECONDARY", "8.0.40"), (4, "UNREACHABLE", "", ""))))

    def replica(self, verb):
        if verb != "REPLICA":
            raise SQLError(1064, "You have an error in your SQL syntax")
        return table()

    def binlog(self, sql):
        if "BINARY" in sql:
            raise SQLError(1064, "You have an error in your SQL syntax near 'BINARY LOG STATUS'")
        return table({"File": "binlog.000009", "Position": 1234, "Binlog_Do_DB": "", "Binlog_Ignore_DB": "", "Executed_Gtid_Set": "uuid-1:1-99,\nuuid-2:1-5"})

    def __call__(self, sql):
        for key, fn in (("UNIX_TIMESTAMP", self.status), ("SHOW GLOBAL VARIABLES", lambda: table(*({"Variable_name": k, "Value": v}
                                                                                                for k, v in self.variables.items()))),
                        ("INNODB_METRICS", self.innodb_metrics), ("performance_schema.processlist", self.processlist),
                        ("SELECT * FROM information_schema.PROCESSLIST", self.processlist),
                        ("SELECT trx_mysql_thread_id", lambda: table(*({**t, "now": NOW} for t in self.trx()))), ("SELECT t.*", self.txns),
                        ("data_lock_waits", self.lock_waits), ("INNODB_LOCK_WAITS", self.lock_waits_57), ("metadata_locks", self.mdl),
                        ("events_waits_summary", self.waits), ("file_summary", self.files), ("by_digest", self.digests),
                        ("information_schema.TABLES", self.tables), ("ENGINE INNODB STATUS", self.innodb), ("replication_group_members", self.members),
                        ("SHOW REPLICA STATUS", lambda: self.replica("REPLICA")), ("SHOW SLAVE STATUS", lambda: self.replica("SLAVE")),
                        ("SHOW ALL SLAVES", lambda: self.replica("ALL")), ("BINARY LOG", lambda: self.binlog("BINARY")), ("MASTER", lambda: self.binlog("MASTER"))):
            if key in sql:
                return fn()
        raise KeyError(sql)

    def lock_waits_57(self):
        raise AssertionError("8.0 query should be used")


class MariaDB(Fake):
    """performance_schema가 꺼진 MariaDB: 이름이 다른 컬럼, 여러 복제 채널."""
    version, comment = "11.4.8-MariaDB-log", "mariadb.org binary distribution"
    variables = {"version": "11.4.8-MariaDB-log", "hostname": "maria1", "max_connections": "40", "innodb_buffer_pool_size": "134217728",
                 "innodb_log_file_size": "100663296", "performance_schema": "OFF", "log_bin": "OFF", "gtid_strict_mode": "OFF", "server_id": "3",
                 "read_only": "ON"}
    deadlock, replicas = "deadlock_mariadb.txt", 0
    gauges = {**Fake.gauges, "Innodb_row_lock_current_waits": 2, "Innodb_page_size": 0, "Innodb_buffer_pool_pages_free": 10,
              "Innodb_buffer_pool_pages_dirty": 7000, "Innodb_data_pending_fsyncs": 3}

    def innodb_metrics(self):
        return table({"NAME": "trx_rseg_history_len", "COUNT": 2000000, "ENABLED": 1}, {"NAME": "lock_deadlocks", "COUNT": 5, "ENABLED": 0})

    def processlist(self):
        names, rows = super().processlist()[0]
        return [(names + ["TIME_MS", "MEMORY_USED", "INFO_BINARY"], [r + (decimal.Decimal("1234.567") * r[0], 80000, b"\xed\x95\x9c") for r in rows])]

    def lock_waits(self):
        raise SQLError(1146, "Table 'performance_schema.data_lock_waits' doesn't exist")

    def lock_waits_57(self):
        return table({"waiting_thread": 14, "blocking_thread": 13, "blocking_state": "RUNNING", "wait_secs": 9, "lock_mode": "X", "lock_type": "RECORD",
                      "object_name": "`shop`.`orders`", "index_name": "PRIMARY", "lock_data": "42, 'a b'"})

    def mdl(self):
        return table()

    waits = files = digests = members = mdl

    def replica(self, verb):
        if verb != "ALL":
            raise AssertionError(verb)
        def ch(name, io, sql, lag, err=""):
            return {"Connection_name": name, "Slave_SQL_State": "", "Slave_IO_State": "Waiting for master to send event", "Master_Host": "src" + name,
                    "Master_Port": 3307, "Master_Log_File": "bin.000007", "Read_Master_Log_Pos": 4444, "Relay_Master_Log_File": "bin.000006",
                    "Slave_IO_Running": io, "Slave_SQL_Running": sql, "Exec_Master_Log_Pos": 333, "Seconds_Behind_Master": lag,
                    "Last_IO_Error": "", "Last_SQL_Error": err, "Slave_SQL_Running_State": "Slave has read all relay log"}
        return table(ch("", "Yes", "Yes", 3), ch("eu", "Yes", "Yes", 75), ch("us", "Connecting", "No", None, "Error 'Duplicate entry'\n on query"))


class Restricted(Fake):
    """권한이 거의 없는 계정으로 본 8.0 복제본."""
    variables = {**Fake.variables, "log_bin": "OFF", "super_read_only": "ON", "server_id": "2"}
    replicas = 0

    def innodb_metrics(self):
        raise SQLError(1227, "Access denied; you need (at least one of) the PROCESS privilege(s) for this operation")

    trx = txns = lock_waits = lock_waits_57 = mdl = members = innodb = innodb_metrics
    waits = files = digests = tables = Fake.denied

    def __call__(self, sql):
        if "SELECT trx_mysql" in sql:
            return self.innodb_metrics()
        if "information_schema.PROCESSLIST" in sql and "UNIX_TIMESTAMP" not in sql:
            raise SQLError(1109, "Unknown table 'PROCESSLIST' in information_schema")
        return super().__call__(sql)

    def replica(self, verb):
        if verb == "REPLICA":
            raise SQLError(1064, "You have an error in your SQL syntax")
        return table({"Slave_IO_State": "Waiting for source", "Master_Host": "db1", "Master_Port": 3306, "Master_Log_File": "b.1", "Read_Master_Log_Pos": 4,
                      "Relay_Master_Log_File": "b.1", "Slave_IO_Running": "Yes", "Slave_SQL_Running": "Yes", "Exec_Master_Log_Pos": 4,
                      "Seconds_Behind_Master": 0, "Last_IO_Error": "", "Last_SQL_Error": "", "Channel_Name": ""})


class NoReplPrivilege(Restricted):
    def replica(self, verb):
        if verb != "REPLICA":
            raise AssertionError("must stop after a privilege error")
        raise SQLError(1227, "Access denied; you need (at least one of) the REPLICATION CLIENT privilege(s) for this operation")


if sys.argv[1:] == ["synthetic"]:
    for name, fake in (("group-80", Fake), ("mariadb", MariaDB), ("restricted", Restricted), ("no-repl-privilege", NoReplPrivilege)):
        record(name, fake(), ROOT / "internal" / "mysql" / "testdata" / f"{name}.json", pause=0)
else:
    out, host, port, user, pw = sys.argv[1:]
    conn = open_connection(ConnectOpts(host=host, port=int(port), user=user, password=pw))

    def source(sql):
        with conn.cursor() as cur:
            cur.execute(sql)
            sets = []
            while True:
                if cur.description is not None:
                    sets.append(([d[0] for d in cur.description], cur.fetchall()))
                if not cur.nextset():
                    return sets or [([], [])]

    record(f"{host}:{port}", source, pathlib.Path(out))
