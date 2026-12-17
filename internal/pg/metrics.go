package pg

import (
	"fmt"
	"strings"

	"dbtop/internal/grid"
)

// 상태 샘플(status.sql 결과 한 행)에서 파생된 지표: 특정 시점의 게이지 값과
// 연속된 두 샘플로 계산한 초당 변화율.

func versionName(s *grid.Doc) string {
	// "16.4 (Debian 16.4-1.pgdg120+1)" → "16.4"
	if v, _, _ := strings.Cut(s.Str("version"), " "); v != "" {
		return v
	}
	if n := int(s.Num("version_num")); n != 0 {
		return fmt.Sprintf("%d.%d", n/10000, n%10000)
	}
	return "?"
}

// gauges는 상태 샘플 하나에서 얻는 특정 시점의 값이다.
type gauges struct {
	host, version             string
	standby                   bool
	uptime                    float64
	maxConns, conns, total    float64
	active, idleInTxn         float64
	lockWaiting               float64 // 락을 기다리는 백엔드
	lockWaits                 float64 // 승인되지 않은 락 요청 (pg_locks)
	autovacuum                float64
	longestXact, longestQuery float64
	oldestXminAge             float64
	maxXidAge, freezeMaxAge   float64
	sharedBuffers, blockSize  float64
	hitRatio                  float64 // 통계 초기화 이후 누적
	replicas                  float64
	replicaLag, replicaBytes  *float64 // 프라이머리: 가장 느린 복제본
	replayDelay               *float64 // 스탠바이: 마지막으로 재생한 트랜잭션 이후 경과
	receiver                  string
	slots, slotsInactive      float64
}

func newGauges(s *grid.Doc) gauges {
	host := s.Str("cluster_name")
	if host == "" {
		host, _, _ = strings.Cut(s.Str("server_addr"), "/")
	}
	if port := int(s.Num("port")); host != "" && port != 0 {
		host = fmt.Sprintf("%s:%d", host, port)
	}
	read, hit := s.Num("db", "blks_read"), s.Num("db", "blks_hit")
	g := gauges{
		host: host, version: versionName(s), standby: s.Bool("in_recovery"),
		uptime: max(0, s.Num("now")-s.Num("start_time")), maxConns: s.Num("max_connections"),
		conns: s.Num("act", "client"), total: s.Num("act", "total"), active: s.Num("act", "active"),
		idleInTxn: s.Num("act", "idle_in_txn"), lockWaiting: s.Num("act", "lock_waiting"),
		lockWaits: s.Num("lock_waits"), autovacuum: s.Num("act", "autovacuum"),
		longestXact: s.Num("act", "longest_xact"), longestQuery: s.Num("act", "longest_query"),
		oldestXminAge: s.Num("act", "oldest_xmin_age"), maxXidAge: s.Num("max_xid_age"),
		freezeMaxAge: s.Num("freeze_max_age"), sharedBuffers: s.Num("shared_buffers"),
		blockSize: s.Num("block_size"), hitRatio: grid.Pct(hit, read+hit),
		replicas: s.Num("repl", "replicas"), replicaLag: s.OptNum("repl", "max_replay_lag"),
		replicaBytes: s.OptNum("repl", "max_replay_bytes"), receiver: s.Str("receiver"),
		slots: s.Num("slots", "slots"), slotsInactive: s.Num("slots", "inactive"),
	}
	if g.blockSize == 0 {
		g.blockSize = 8192
	}
	if g.standby {
		g.replayDelay = s.OptNum("replay_delay")
	}
	return g
}

func (g *gauges) role() string {
	if g.standby {
		return "standby"
	}
	return "primary"
}

func (g *gauges) connPct() float64 { return grid.Pct(g.total, g.maxConns) }

// xidPct는 가장 오래된 datfrozenxid 나이의 wraparound(약 21억) 대비 비율이다.
func (g *gauges) xidPct() float64 { return grid.Pct(g.maxXidAge, 2147483647) }

// lag는 역할에 맞는 복제 지연(초): 스탠바이는 자신의 재생 지연, 프라이머리는 가장 느린 복제본.
func (g *gauges) lag() *float64 {
	if g.standby {
		return g.replayDelay
	}
	return g.replicaLag
}

func (g *gauges) freeze() float64 {
	if g.freezeMaxAge == 0 {
		return 200_000_000
	}
	return g.freezeMaxAge
}

// rates는 두 상태 샘플의 차이다.
type rates struct {
	cur, prev *grid.Doc
	dt        float64
}

// newRates의 시간은 서버 시계 기준이라 네트워크 지연에 영향받지 않는다.
// 그 사이에 서버가 재시작됐거나 샘플이 하나뿐이면 nil.
func newRates(cur, prev *grid.Doc) *rates {
	if cur == nil || prev == nil || cur.Num("start_time") != prev.Num("start_time") {
		return nil
	}
	c, p := cur.OptNum("now"), prev.OptNum("now")
	if c == nil || p == nil || *c <= *p {
		return nil
	}
	return &rates{cur, prev, *c - *p}
}

// per는 경로의 누적값이 초당 얼마나 늘었는지다. 줄었으면(초기화, 승격) 0.
func (r *rates) per(path ...string) float64 {
	return max(0, r.cur.Num(path...)-r.prev.Num(path...)) / r.dt
}

func (r *rates) tps() float64 { return r.per("db", "commits") + r.per("db", "rollbacks") }

func (r *rates) checkpoints() float64 { return r.per("bgw", "ckpt_timed") + r.per("bgw", "ckpt_req") }

// hitRatio는 이 구간의 버퍼 적중률. 읽은 블록이 없으면 nil.
func (r *rates) hitRatio() *float64 {
	return grid.OptPct(r.per("db", "blks_hit"), r.per("db", "blks_read")+r.per("db", "blks_hit"))
}
