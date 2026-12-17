package mssql

import (
	"fmt"
	"strings"

	"dbtop/internal/grid"
)

// 상태 샘플(parseStatus가 만드는 Doc)에서 파생된 지표: 특정 시점의 게이지 값과
// 연속된 두 샘플로 계산한 초당 변화율.

var releaseNames = map[string]string{"17": "2025", "16": "2022", "15": "2019", "14": "2017", "13": "2016", "12": "2014", "11": "2012", "10": "2008"}

// versionName: "16.0.1220.3" → "2022 (16.0.1220)".
func versionName(v string) string {
	parts := strings.Split(v, ".")
	short := strings.Join(parts[:min(3, len(parts))], ".")
	if name := releaseNames[parts[0]]; name != "" {
		return name + " (" + short + ")"
	}
	return short
}

// gauges는 상태 샘플 하나에서 얻는 특정 시점의 값이다.
type gauges struct {
	s                                          *grid.Doc
	host, version, edition, role, ag           string
	uptime, cpus                               float64
	cpuSQL, cpuOther                           *float64 // %
	conns, sessions, active, blocked, openTran float64
	runnable, workers, pendingIO               float64
	ple, hitRatio, grantsPending               float64
	totalKB, targetKB                          float64 // Total / Target Server Memory
}

func newGauges(s *grid.Doc) gauges {
	g := gauges{
		s: s, host: s.Str("host"), version: versionName(s.Str("version")), role: s.Str("role"), ag: s.Str("ag"),
		uptime: secsBetween(s.Time("now"), s.Time("start_time")), cpus: s.Num("cpu_count"),
		cpuSQL: s.OptNum("cpu", "sql"), sessions: s.Num("sessions", "user"), active: s.Num("sessions", "active"),
		blocked: s.Num("sessions", "blocked"), openTran: s.Num("sessions", "open_tran"), runnable: s.Num("sessions", "runnable"),
		workers: s.Num("sessions", "workers"), pendingIO: s.Num("sessions", "pending_io"),
	}
	g.edition, _, _ = strings.Cut(s.Str("edition"), " Edition")
	g.edition = strings.ReplaceAll(g.edition, " (64-bit)", "")
	if g.role == "" {
		g.role = "standalone"
		if s.Num("hadr") != 0 {
			g.role = "AG (no role)"
		}
	}
	if idle := s.OptNum("cpu", "idle"); g.cpuSQL != nil && idle != nil {
		other := max(0, 100-*idle-*g.cpuSQL)
		g.cpuOther = &other
	}
	g.conns, g.ple, g.grantsPending = g.counter("user_connections"), g.counter("ple"), g.counter("grants_pending")
	g.hitRatio = grid.Pct(g.counter("hit_ratio"), g.counter("hit_ratio_base"))
	g.totalKB, g.targetKB = g.counter("total_server_kb"), g.counter("target_server_kb")
	return g
}

// counter는 gaugeCounters의 값이다.
func (g *gauges) counter(name string) float64 { return g.s.Num("counters", gaugeCounters[name]) }

func (g *gauges) roleAG() string { return strings.TrimSpace(g.role + " " + g.ag) }

func (g *gauges) memPct() float64 { return grid.Pct(g.totalKB, g.targetKB) }

func (g *gauges) cpuText() string {
	if g.cpuSQL == nil {
		return "n/a"
	}
	text := fmt.Sprintf("sql %.0f%%", *g.cpuSQL)
	if g.cpuOther != nil {
		text += fmt.Sprintf(" other %.0f%%", *g.cpuOther)
	}
	return text
}

// rates는 두 상태 샘플의 차이다.
type rates struct {
	cur, prev *grid.Doc
	dt        float64
	waitMs    float64 // 초당 대기 시간(ms), 무해한 대기 제외
	topWait   string  // 이 구간에서 가장 많이 기다린 대기 유형
}

// newRates의 시간은 서버 자체 시계(ms_ticks) 기준이라 네트워크 지연에 영향받지 않는다.
// 그 사이에 서버가 재시작됐거나 샘플이 하나뿐이면 nil.
func newRates(cur, prev *grid.Doc) *rates {
	if cur == nil || prev == nil || !cur.Time("start_time").Equal(prev.Time("start_time")) {
		return nil
	}
	c, p := cur.OptNum("ms_ticks"), prev.OptNum("ms_ticks")
	if c == nil || p == nil || *c <= *p {
		return nil
	}
	r := &rates{cur: cur, prev: prev, dt: (*c - *p) / 1000}
	best := 0.0
	for _, name := range cur.Doc("waits").Keys() {
		if isBenignWait(name) {
			continue
		}
		d := max(0, waitOf(cur, name).ms-waitOf(prev, name).ms)
		r.waitMs += d / r.dt
		if d > best {
			r.topWait, best = name, d
		}
	}
	return r
}

func (r *rates) delta(path ...string) float64 { return max(0, r.cur.Num(path...)-r.prev.Num(path...)) }

// per는 rateCounters의 초당 값이다.
func (r *rates) per(name string) float64 { return r.delta("counters", rateCounters[name]) / r.dt }

// io는 전체 파일 I/O 합계의 초당 값이다.
func (r *rates) io(key string) float64 { return r.delta("io", key) / r.dt }

// 이 구간의 요청 하나당 걸린 ms.
func (r *rates) readLatency() float64 {
	return ratio(r.delta("io", "stall_read_ms"), r.delta("io", "reads"))
}
func (r *rates) writeLatency() float64 {
	return ratio(r.delta("io", "stall_write_ms"), r.delta("io", "writes"))
}

// waitStat은 대기 유형 하나의 누적값이다. 상태 샘플의 "waits"에 이름별로 들어 있다.
type waitStat struct{ tasks, ms, signal float64 }

// waitOf는 없으면 0이다.
func waitOf(s *grid.Doc, name string) waitStat {
	w, _ := s.Get("waits", name).(waitStat)
	return w
}
