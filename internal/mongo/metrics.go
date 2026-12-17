package mongo

import (
	"strings"

	"dbtop/internal/grid"
)

// serverStatus에서 파생된 지표: 특정 시점의 게이지 값과 연속된 두 표본으로 계산한 초당 변화율.

// gauges는 serverStatus 문서 하나에서 얻는 특정 시점의 값이다.
type gauges struct {
	host, version, process, role, set, engine string
	uptime                                    float64
	connCurrent, connAvailable, connActive    float64
	queueR, queueW, activeR, activeW          float64
	cacheUsed, cacheMax, cacheDirty           float64
	ticketsROut, ticketsRTotal                float64
	ticketsWOut, ticketsWTotal                float64
	txnActive, txnInactive, txnOpen           float64
	residentMB                                float64
}

func newGauges(s *grid.Doc) gauges {
	cache := func(k string) float64 { return s.Num("wiredTiger", "cache", k) }
	// MongoDB 7.0부터 티켓 정보가 queues.execution.* 으로 옮겨졌다.
	ticket := func(rw, f string) float64 {
		if v := s.OptNum("queues", "execution", rw, f); v != nil {
			return *v
		}
		return s.Num("wiredTiger", "concurrentTransactions", rw, f)
	}
	g := gauges{
		host: str(s, "host"), version: str(s, "version"), process: str(s, "process"), role: "OTHER", set: str(s, "repl", "setName"),
		engine: str(s, "storageEngine", "name"), uptime: s.Num("uptime"),
		connCurrent: s.Num("connections", "current"), connAvailable: s.Num("connections", "available"), connActive: s.Num("connections", "active"),
		queueR: s.Num("globalLock", "currentQueue", "readers"), queueW: s.Num("globalLock", "currentQueue", "writers"),
		activeR: s.Num("globalLock", "activeClients", "readers"), activeW: s.Num("globalLock", "activeClients", "writers"),
		cacheUsed: cache("bytes currently in the cache"), cacheMax: cache("maximum bytes configured"), cacheDirty: cache("tracked dirty bytes in the cache"),
		ticketsROut: ticket("read", "out"), ticketsRTotal: ticket("read", "totalTickets"),
		ticketsWOut: ticket("write", "out"), ticketsWTotal: ticket("write", "totalTickets"),
		txnActive: s.Num("transactions", "currentActive"), txnInactive: s.Num("transactions", "currentInactive"), txnOpen: s.Num("transactions", "currentOpen"),
		residentMB: s.Num("mem", "resident"),
	}
	switch {
	case g.mongos():
		g.role = "mongos"
	case s.Get("repl") == nil:
		g.role = "standalone"
	case truthy(s, "repl", "isWritablePrimary") || truthy(s, "repl", "ismaster"):
		g.role = "PRIMARY"
	case truthy(s, "repl", "secondary"):
		g.role = "SECONDARY"
	case truthy(s, "repl", "arbiterOnly"):
		g.role = "ARBITER"
	}
	return g
}

func (g *gauges) mongos() bool       { return strings.Contains(g.process, "mongos") }
func (g *gauges) usedPct() float64   { return grid.Pct(g.cacheUsed, g.cacheMax) }
func (g *gauges) dirtyPct() float64  { return grid.Pct(g.cacheDirty, g.cacheMax) }
func (g *gauges) queued() float64    { return g.queueR + g.queueW }
func (g *gauges) roleText() string   { return strings.TrimSpace(g.role + " " + g.set) }
func (g *gauges) queueText() string  { return grid.Disp(g.queueR) + "|" + grid.Disp(g.queueW) }
func (g *gauges) activeText() string { return grid.Disp(g.activeR) + "|" + grid.Disp(g.activeW) }

// rates는 두 serverStatus 표본의 차이다.
type rates struct {
	cur, prev *grid.Doc
	dt        float64
}

// newRates는 네트워크 지연이 변화율을 왜곡하지 않도록 서버 자체 시계(uptimeMillis)를 쓴다.
// 그 사이에 서버가 재시작됐거나 표본이 하나뿐이면 nil.
func newRates(cur, prev *grid.Doc) *rates {
	c, p := cur.OptNum("uptimeMillis"), prev.OptNum("uptimeMillis")
	if c == nil || p == nil || *c <= *p {
		return nil
	}
	return &rates{cur, prev, (*c - *p) / 1000}
}

// per는 누적 카운터의 초당 값이다 (음수가 되지 않음).
func (r *rates) per(path ...string) float64 {
	return max(0, r.cur.Num(path...)-r.prev.Num(path...)) / r.dt
}

// sum은 section 아래 여러 카운터의 합이다.
func (r *rates) sum(section string, names ...string) (total float64) {
	for _, n := range names {
		total += r.per(section, n)
	}
	return total
}

var opNames = []string{"insert", "query", "update", "delete", "getmore", "command"}

func (r *rates) op(name string) float64 { return r.per("opcounters", name) }
func (r *rates) totalOps() float64      { return r.sum("opcounters", opNames...) }
func (r *rates) replOps() float64       { return r.sum("opcountersRepl", opNames...) }
func (r *rates) docs(name string) float64 {
	return r.per("metrics", "document", name)
}

// latencyMs는 opLatencies 버킷의 구간 평균 지연이다.
func (r *rates) latencyMs(bucket string) float64 {
	diff := func(f string) float64 {
		return r.cur.Num("opLatencies", bucket, f) - r.prev.Num("opLatencies", bucket, f)
	}
	if ops := diff("ops"); ops > 0 {
		return diff("latency") / ops / 1000
	}
	return 0
}
