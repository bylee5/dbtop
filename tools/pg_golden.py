"""Python판 postgresqltop의 출력을 기준 데이터(internal/pg/testdata/*.json)로 기록한다.

    python tools/pg_golden.py NAME HOST PORT USER PASSWORD

서버가 돌려준 원본 행과, Python판이 그 행으로 만든 표·헤더·화면·상세 텍스트를 함께 저장한다.
Go 테스트(golden_test.go)는 같은 행을 넣어 같은 결과가 나오는지 본다.

Python판 소스가 이 저장소 옆에 있어야 한다: git clone https://github.com/bylee5/postgresqltop"""
import decimal
import json
import pathlib
import sys
import time

ROOT = pathlib.Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT.parent / "postgresqltop"))
from postgresqltop import views  # noqa: E402
from postgresqltop.app import App, Help, Picker  # noqa: E402
from postgresqltop.collector import CollectError, Collector, ConnectOpts  # noqa: E402
from postgresqltop.model import Mode  # noqa: E402
from postgresqltop.ui import Buffer, UiState, draw  # noqa: E402
from postgresqltop.util import pretty  # noqa: E402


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
    if isinstance(v, list):
        return ["l", v]
    if isinstance(v, dict):
        return ["j", [[k, enc(x)] for k, x in v.items()]]
    raise TypeError(type(v))


def main():
    name, host, port, user, password = sys.argv[1:6]
    c = Collector(ConnectOpts(host=host, port=port, user=user, password=password))
    recorded = {}
    real = c._query

    def query(sql, what, params=None):
        try:
            rows = real(sql, what, params)
        except CollectError as e:
            recorded[what] = [[["error", ["s", str(e)]]]]
            raise
        recorded[what] = [enc(r)[1] for r in rows]
        return rows

    c._query = query
    app = App([name], Mode.QUERIES, 2.0, False)
    steps = []
    for rnd in range(3):
        for m in Mode:
            c._statements_at, c._sizes_cache = -1e9, None
            recorded.clear()
            snap = c.collect(m, True)
            app.servers[0].apply(snap)
            steps.append({"mode": m.key, "taken": snap.taken, "rows": dict(recorded)})
        time.sleep(1.5)
    expect = []
    for m in Mode:
        app.mode = m
        for idle in (False, True):
            app.show_idle, app.selected = idle, 0
            t = app.table()
            e = {"mode": m.key, "idle": idle, "title": t.title, "tsv": views.to_tsv(t, True),
                 "tones": [r.tone.value for r in t.rows],
                 "details": [None if r.detail is None else pretty(r.detail) for r in t.rows[:5]],
                 "header": views.header(app.cur()), "screens": []}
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
    out = ROOT / "internal" / "pg" / "testdata" / f"{name}.json"
    out.write_text(json.dumps({"name": name, "version": c.version, "steps": steps, "expect": expect,
                               "popups": popups}, ensure_ascii=False), encoding="utf-8", newline="\n")
    print(out, len(steps), "steps")


main()
