// Package mongo는 mongodbtop의 MongoDB 전용 부분이다.
package mongo

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"dbtop/internal/grid"
)

const AppName = "mongodbtop"

// 화면 모드. innotop과 똑같이 대문자 키로 선택한다.
const (
	Queries      = 'Q' // 실행 중인 작업 ($currentOp)
	Transactions = 'T' // 열린 다중 문서 트랜잭션
	Locks        = 'L' // 락 / 래치를 기다리는 작업
	Commands     = 'C' // 커맨드 카운터와 초당 처리량
	Status       = 'S' // 갱신마다 주요 지표를 한 줄씩
	Buffers      = 'B' // WiredTiger 캐시 / 티켓
	Replication  = 'R' // 레플리카셋 멤버와 지연
	Top          = 'O' // top 커맨드의 컬렉션별 활동
	Databases    = 'D' // dbStats의 데이터베이스 크기
	Overview     = 'A' // 모든 서버를 한 줄씩 요약
)

func subDoc(d *grid.Doc, path ...string) *grid.Doc {
	s, _ := d.Get(path...).(*grid.Doc)
	return s
}

// docs는 배열 안의 문서들이다.
func docs(v any) []*grid.Doc {
	var out []*grid.Doc
	list, _ := v.([]any)
	for _, e := range list {
		if d, ok := e.(*grid.Doc); ok {
			out = append(out, d)
		}
	}
	return out
}

// --- 작업 (Q, T, L 모드) ---

type Txn struct {
	Number                             int64
	OpenSecs, ActiveSecs, InactiveSecs float64
	ReadConcern                        string
}

// 작업의 커맨드를 보여 줄 때 잡음만 되는 필드들.
var noisyFields = []string{"lsid", "$clusterTime", "$db", "$readPreference", "$audit", "$client", "txnNumber", "autocommit"}

func compactCommand(cmd *grid.Doc) string {
	c := grid.NewDoc()
	for _, k := range cmd.Keys() {
		if !slices.Contains(noisyFields, k) {
			c.Set(k, cmd.Get(k))
		}
	}
	return grid.Truncate(compact(c), 1000)
}

// Op는 $currentOp의 항목 하나다.
type Op struct {
	ID                                any // opid. mongos에서는 "shard:번호" 문자열
	IDText, Kind, Op, NS, Client, App string
	User, Desc, Plan, Command, Msg    string
	WaitingFor                        string // "" | "lock" | "latch:…" | "flowControl"
	Locks                             string
	Active                            bool
	Secs                              float64
	Yields                            int64
	LSID                              *grid.Doc
	LSIDText                          string
	Txn                               *Txn
	Raw                               *grid.Doc
}

func newOp(d *grid.Doc) Op {
	o := Op{
		ID: d.Get("opid"), IDText: str(d, "opid"), Kind: str(d, "type"), Op: str(d, "op"), NS: str(d, "ns"),
		Client: cmp.Or(str(d, "client"), str(d, "client_s")), App: str(d, "appName"), Desc: str(d, "desc"), Plan: str(d, "planSummary"),
		Msg: str(d, "msg"), Active: truthy(d, "active"), Secs: d.Num("secs_running"), Yields: int64(d.Num("numYields")), Raw: d,
	}
	if us := d.OptNum("microsecs_running"); us != nil {
		o.Secs = *us / 1e6
	}
	var users []string
	for _, u := range docs(d.Get("effectiveUsers")) {
		users = append(users, str(u, "user")+"@"+str(u, "db"))
	}
	o.User = strings.Join(users, ",")
	if cmd := subDoc(d, "command"); cmd != nil {
		orig := subDoc(d, "cursor", "originatingCommand")
		if orig != nil && slices.Contains(cmd.Keys(), "getMore") { // 원래 커맨드를 보여 주는 편이 훨씬 유용하다
			o.Command = "getMore ← " + compactCommand(orig)
		} else {
			o.Command = compactCommand(cmd)
		}
	}
	if o.LSID = subDoc(d, "lsid"); o.LSID.Get("id") != nil {
		o.LSIDText = grid.Truncate(compact(o.LSID.Get("id")), 12)
	}
	// retryable write에도 transaction 항목이 있지만 autocommit: false가 없다. 다중 문서 트랜잭션이 아니다.
	if t := subDoc(d, "transaction"); t.Get("parameters", "autocommit") == false {
		o.Txn = &Txn{int64(t.Num("parameters", "txnNumber")), t.Num("timeOpenMicros") / 1e6, t.Num("timeActiveMicros") / 1e6,
			t.Num("timeInactiveMicros") / 1e6, str(t, "parameters", "readConcern", "level")}
	}
	switch latch := subDoc(d, "waitingForLatch"); {
	case truthy(d, "waitingForLock"):
		o.WaitingFor = "lock"
	case latch != nil:
		o.WaitingFor = "latch:" + str(latch, "captureName")
	case truthy(d, "waitingForFlowControl"):
		o.WaitingFor = "flowControl"
	}
	if l := subDoc(d, "locks"); len(l.Keys()) > 0 {
		o.Locks = compact(l)
	}
	return o
}

// isBackground는 실행 중으로 보이지만 실제 작업은 아닌 롱폴링/내부 항목인지.
// 예: 드라이버의 대기형 hello, Checkpointer 같은 서버 스레드. 기본으로 숨긴다.
func (o *Op) isBackground() bool {
	has := func(k string) bool { return slices.Contains(subDoc(o.Raw, "command").Keys(), k) }
	awaitableHello := has("maxAwaitTimeMS") && (has("hello") || has("isMaster") || has("ismaster"))
	internalThread := o.Client == "" && (o.Op == "" || o.Op == "none")
	tailingOplog := o.NS == "local.oplog.rs" && o.Op == "getmore"
	return awaitableHello || internalThread || tailingOplog
}

// --- 복제 (R, A 모드) ---

type Member struct {
	Name, State, SyncSource, Message string
	StateNum                         int64
	Health, Uptime                   float64
	Optime                           time.Time // 아비터는 zero
	Lag, PingMs                      *float64
	Self                             bool
	Raw                              *grid.Doc
}

type ReplStatus struct {
	Set         string
	Members     []Member
	OplogWindow *float64 // 초
	Err         string   // 레플리카셋 멤버가 아니거나 커맨드가 실패했을 때
}

func newReplStatus(d *grid.Doc) *ReplStatus {
	r := &ReplStatus{Set: str(d, "set")}
	var primary, newest time.Time
	for _, m := range docs(d.Get("members")) {
		x := Member{
			Name: str(m, "name"), State: str(m, "stateStr"), StateNum: int64(m.Num("state")), Health: m.Num("health"), Uptime: m.Num("uptime"),
			Optime: m.Time("optimeDate"), PingMs: m.OptNum("pingMs"), SyncSource: cmp.Or(str(m, "syncSourceHost"), str(m, "syncingTo")),
			Message: cmp.Or(str(m, "lastHeartbeatMessage"), str(m, "infoMessage")), Self: truthy(m, "self"), Raw: m,
		}
		if x.StateNum == 1 && primary.IsZero() {
			primary = x.Optime
		}
		if x.Optime.After(newest) {
			newest = x.Optime
		}
		r.Members = append(r.Members, x)
	}
	// 지연은 프라이머리의 optime 기준, 프라이머리가 없으면(선출 중 등) 가장 최신 optime 기준이다.
	ref := primary
	if ref.IsZero() {
		ref = newest
	}
	for i := range r.Members {
		if m := &r.Members[i]; !m.Optime.IsZero() {
			lag := max(0, ref.Sub(m.Optime).Seconds())
			m.Lag = &lag
		}
	}
	return r
}

// selfLag는 이 서버 자신의 복제 지연이다.
func (r *ReplStatus) selfLag() *float64 {
	if r != nil {
		for _, m := range r.Members {
			if m.Self {
				return m.Lag
			}
		}
	}
	return nil
}

// --- 컬렉션별 활동 (O 모드) ---

// topCounters는 top 커맨드의 네임스페이스 하나의 누적 카운터 경로다. 시간은 µs.
var topCounters = [][2]string{
	{"total", "time"}, {"readLock", "time"}, {"writeLock", "time"}, {"total", "count"}, {"readLock", "count"}, {"writeLock", "count"},
	{"queries", "count"}, {"getmore", "count"}, {"insert", "count"}, {"update", "count"}, {"remove", "count"}, {"commands", "count"},
}

const topTimes = 3 // 앞의 세 개는 시간

type topRow struct {
	ns string
	v  [12]float64 // topCounters 순서
}

func parseTop(d *grid.Doc) []topRow {
	totals := subDoc(d, "totals")
	var out []topRow
	for _, ns := range totals.Keys() {
		e := subDoc(totals, ns)
		if e == nil { // "note" 문자열 항목
			continue
		}
		r := topRow{ns: ns}
		for i, p := range topCounters {
			r.v[i] = e.Num(p[0], p[1])
		}
		out = append(out, r)
	}
	return out
}

// topRates는 두 표본 사이의 초당 변화율이다. 시간은 "1초 중 소비된 비율(%)", 즉 부하로 바꾼다.
// 새로 생긴 네임스페이스는 0에서 시작한 것으로 본다.
func topRates(cur, prev []topRow, dt float64) []topRow {
	dt = max(dt, 1e-3)
	before := make(map[string]topRow, len(prev))
	for _, p := range prev {
		before[p.ns] = p
	}
	out := make([]topRow, len(cur))
	for i, c := range cur {
		out[i].ns = c.ns
		for j := range c.v {
			out[i].v[j] = max(0, c.v[j]-before[c.ns].v[j]) / dt
			if j < topTimes {
				out[i].v[j] /= 1e4
			}
		}
	}
	slices.SortFunc(out, func(a, b topRow) int { return cmp.Or(cmp.Compare(b.v[0], a.v[0]), cmp.Compare(a.ns, b.ns)) })
	return out
}

// --- 데이터베이스 (D 모드) ---

type DBStat struct {
	Name string
	D    *grid.Doc // dbStats. 읽지 못했으면 nil
}

func (s *DBStat) onDisk() float64 { return s.D.Num("storageSize") + s.D.Num("indexSize") }
