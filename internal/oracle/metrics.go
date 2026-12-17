package oracle

import (
	"cmp"
	"strings"

	"dbtop/internal/grid"
)

// 상태 샘플(parseStatus가 만드는 Doc)에서 파생된 지표: 특정 시점의 게이지 값과
// 연속된 두 샘플로 계산한 초당 변화율.

// waitStat은 대기 이벤트 하나의 누적값이다. 상태 샘플의 "waits"에 이름별로 들어 있다.
type waitStat struct {
	class     string
	waits, us float64 // 전체
	fgUs      float64 // 그중 사용자 세션
}

// waitOf는 없으면 0이다.
func waitOf(s *grid.Doc, name string) waitStat {
	w, _ := s.Get("waits", name).(waitStat)
	return w
}

// parseStatus는 세 쿼리의 결과를 상태 샘플 하나로 모은다.
func parseStatus(server *grid.Doc, metrics, waits []*grid.Doc) *grid.Doc {
	s := server.With()
	groups := map[string]*grid.Doc{}
	for _, k := range []string{"stat", "time", "os", "pga", "sga", "limit", "max", "txn", "sess"} {
		groups[k] = grid.NewDoc()
		s.Set(k, groups[k])
	}
	for _, r := range metrics {
		if g := groups[strings.TrimSpace(r.Str("k"))]; g != nil {
			g.Set(strings.TrimSpace(r.Str("n")), r.Get("v"))
		}
	}
	w := grid.NewDoc()
	for _, r := range waits {
		w.Set(r.Str("event"), waitStat{r.Str("wait_class"), r.Num("total_waits"), r.Num("time_waited_micro"),
			r.Num("time_waited_micro_fg")})
	}
	s.Set("waits", w)
	return s
}

// gauges는 상태 샘플 하나에서 얻는 특정 시점의 값이다.
type gauges struct {
	s                                       *grid.Doc
	instance, version, role, openMode, name string
	container                               string
	uptime, cpus                            float64
	sessions, active, blocked, txns         float64
	sessionMax                              *float64
	sga, pga                                float64
}

func newGauges(s *grid.Doc) gauges {
	g := gauges{
		s: s, instance: s.Str("instance_name"), version: versionName(s), role: s.Str("database_role"), openMode: s.Str("open_mode"),
		name: cmp.Or(s.Str("db_unique_name"), s.Str("db_name")), container: s.Str("container"),
		uptime: s.Num("uptime"), cpus: s.Num("os", "NUM_CPUS"), sessions: s.Num("sess", "user"), active: s.Num("sess", "active"),
		blocked: s.Num("sess", "blocked"), txns: s.Num("txn", "open"), sessionMax: s.OptNum("max", "sessions"),
		sga: s.Num("sga", "Maximum SGA Size") - s.Num("sga", "Free SGA Memory Available"), pga: s.Num("pga", "total PGA allocated"),
	}
	return g
}

// versionName: "19.22.0.0.0", "EE" → "19.22 EE".
func versionName(s *grid.Doc) string {
	parts := strings.Split(cmp.Or(s.Str("version_full"), s.Str("version")), ".")
	return strings.TrimSpace(strings.Join(parts[:min(2, len(parts))], ".") + " " + s.Str("edition"))
}

// roleMode: "PRIMARY", 열려 있는 물리 스탠바이는 "PHYSICAL STANDBY (read only)".
func (g *gauges) roleMode() string {
	if g.openMode == "READ WRITE" || g.openMode == "" {
		return g.role
	}
	return g.role + " (" + strings.ToLower(g.openMode) + ")"
}

func (g *gauges) isStandby() bool { return strings.Contains(g.role, "STANDBY") }

// rates는 두 상태 샘플의 차이다.
type rates struct {
	cur, prev *grid.Doc
	dt        float64
	waitMs    float64 // 초당 사용자 세션의 대기 시간(ms), Idle 제외
	topWait   string  // 이 구간에서 가장 많이 기다린 이벤트
}

// newRates의 시간은 서버 자체 시계(v$timer, 1/100초) 기준이라 네트워크 지연에 영향받지 않는다.
// 그 사이에 서버가 재시작됐거나 샘플이 하나뿐이면 nil.
func newRates(cur, prev *grid.Doc) *rates {
	if cur == nil || prev == nil || !cur.Time("startup_time").Equal(prev.Time("startup_time")) ||
		cur.Str("instance_name") != prev.Str("instance_name") {
		return nil
	}
	c, p := cur.OptNum("hsecs"), prev.OptNum("hsecs")
	if c == nil || p == nil || *c == *p {
		return nil
	}
	ticks := *c - *p
	if ticks < 0 { // 32비트 값이라 약 497일마다 처음으로 돌아간다
		ticks += 1 << 32
	}
	if ticks > 100*86400 {
		return nil
	}
	r := &rates{cur: cur, prev: prev, dt: ticks / 100}
	best := 0.0
	for _, name := range cur.Doc("waits").Keys() {
		w := waitOf(cur, name)
		if w.class == "Idle" || prev.Get("waits", name) == nil {
			continue
		}
		d := max(0, w.fgUs-waitOf(prev, name).fgUs) / 1000
		r.waitMs += d / r.dt
		if d > best {
			r.topWait, best = name, d
		}
	}
	return r
}

func (r *rates) delta(path ...string) float64 { return max(0, r.cur.Num(path...)-r.prev.Num(path...)) }

// per는 v$sysstat 값의 초당 변화다.
func (r *rates) per(stat string) float64 { return r.delta("stat", stat) / r.dt }

// avgSessions는 시간 모델 값(µs)을 평균 활성 세션 수로 바꾼다.
func (r *rates) avgSessions(stat string) float64 { return r.delta("time", stat) / 1e6 / r.dt }

// hostCPU는 호스트 전체의 CPU 사용률(%). 컨테이너 안에서도 호스트 값이다.
func (r *rates) hostCPU() *float64 {
	busy := r.delta("os", "BUSY_TIME")
	return grid.OptPct(busy, busy+r.delta("os", "IDLE_TIME"))
}

// hitRatio는 버퍼 캐시 적중률(%).
func (r *rates) hitRatio() *float64 {
	gets := r.delta("stat", "consistent gets") + r.delta("stat", "db block gets") - r.delta("stat", "physical reads direct")
	if gets <= 0 {
		return nil
	}
	v := max(0, 100*(1-r.delta("stat", "physical reads cache")/gets))
	return &v
}

// avgWait는 이 구간에 이벤트 하나를 기다린 평균 ms. 기다린 적이 없으면 nil.
func (r *rates) avgWait(events ...string) *float64 {
	var us, n float64
	for _, e := range events {
		c, p := waitOf(r.cur, e), waitOf(r.prev, e)
		us += max(0, c.us-p.us)
		n += max(0, c.waits-p.waits)
	}
	if n == 0 {
		return nil
	}
	v := us / n / 1000
	return &v
}
