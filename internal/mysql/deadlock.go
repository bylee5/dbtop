package mysql

import (
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"dbtop/internal/grid"
)

// SHOW ENGINE INNODB STATUS 해석 (D, B 모드).

var sectionRe = regexp.MustCompile(`(?m)^-{3,}\n([A-Z /]+)\n-{3,}$`)

// innodbSections는 {섹션 이름: 본문}이다.
func innodbSections(text string) map[string]string {
	out := map[string]string{}
	ms := sectionRe.FindAllStringSubmatchIndex(text, -1)
	for i, m := range ms {
		end := len(text)
		if i+1 < len(ms) {
			end = ms[i+1][0]
		}
		out[strings.TrimSpace(text[m[2]:m[3]])] = strings.Trim(text[m[1]:end], "\n")
	}
	return out
}

type DeadlockTxn struct {
	No, Thread       int64
	TrxID            string
	User, Host       string
	ActiveSecs       float64
	RowsLocked, Undo string
	Holds, Waits     string // 가진 락, 기다린 락 요약
	Query            string
}

type Deadlock struct {
	When   string
	Txns   []DeadlockTxn
	Victim int64  // 롤백된 트랜잭션의 번호
	Text   string // LATEST DETECTED DEADLOCK 원문
	Err    string
}

var (
	whenRe     = regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d`)
	headRe     = regexp.MustCompile(`(?m)^\*\*\* (.*)$`)
	dlTxnRe    = regexp.MustCompile(`^\((\d+)\) TRANSACTION:?`)
	victimRe   = regexp.MustCompile(`^WE ROLL BACK TRANSACTION \((\d+)\)`)
	activeRe   = regexp.MustCompile(`TRANSACTION (\S+), ACTIVE (\d+) sec`)
	rowLocksRe = regexp.MustCompile(`\d+ lock struct\(s\), heap size \d+, (\d+) row lock\(s\)(?:, undo log entries (\d+))?`)
	threadRe   = regexp.MustCompile(`(?:MySQL|MariaDB) thread id (\d+), OS thread handle \S+, query id \d+ ?([^\n]*)`)
	lockRe     = regexp.MustCompile(`RECORD LOCKS space id \d+ page no \d+ n bits \d+ index (\S+) of table (\S+) trx id (\S+) ([^\n]+)` +
		`|TABLE LOCK table (\S+) trx id (\S+) lock mode ([^\n]+)`)
)

func atoi(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n }

func addItem(list, item string) string {
	if list == "" {
		return item
	}
	if slices.Contains(strings.Split(list, "; "), item) {
		return list
	}
	return list + "; " + item
}

// parseDeadlock은 LATEST DETECTED DEADLOCK 섹션을 해석한다. MySQL 8.0("(1) HOLDS THE LOCK(S)"), 5.7,
// MariaDB("CONFLICTING WITH") 형식을 모두 읽는다: 락 줄의 trx id로 어느 트랜잭션의 락인지 정한다.
func parseDeadlock(status string) *Deadlock {
	text := innodbSections(status)["LATEST DETECTED DEADLOCK"]
	if text == "" {
		return &Deadlock{Err: "no deadlock detected since the server started"}
	}
	first, _, _ := strings.Cut(text, "\n") // "2024-05-01 12:00:00 0x7f…" (뒤는 스레드 핸들)
	first = strings.TrimSpace(first)
	d := &Deadlock{When: first, Text: text}
	if w := whenRe.FindString(first); w != "" {
		d.When = w
	}
	type part struct{ head, body string }
	var locks []part
	heads := headRe.FindAllStringSubmatchIndex(text, -1)
	for i, h := range heads {
		p := part{strings.TrimSpace(text[h[2]:h[3]]), text[h[1]:]}
		if i+1 < len(heads) {
			p.body = text[h[1]:heads[i+1][0]]
		}
		if m := dlTxnRe.FindStringSubmatch(p.head); m != nil {
			d.Txns = append(d.Txns, parseDeadlockTxn(atoi(m[1]), p.body))
		} else if m := victimRe.FindStringSubmatch(p.head); m != nil {
			d.Victim = atoi(m[1])
		} else {
			locks = append(locks, p)
		}
	}
	for _, p := range locks {
		waiting := strings.Contains(p.head, "WAITING FOR THIS LOCK") // 아니면 HOLDS THE LOCK(S) / CONFLICTING WITH
		for _, m := range lockRe.FindAllStringSubmatch(p.body, -1) {
			mode := func(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, " waiting", "")) }
			table := strings.ReplaceAll(m[2]+m[5], "`", "")
			trx, lock := m[3], mode(m[4])+" on "+m[1]+" of "+table
			if m[1] == "" {
				trx, lock = m[6], "table lock "+mode(m[7])+" on "+table
			}
			for i := range d.Txns {
				if t := &d.Txns[i]; t.TrxID == trx {
					if waiting {
						t.Waits = addItem(t.Waits, lock)
					} else {
						t.Holds = addItem(t.Holds, lock)
					}
				}
			}
		}
	}
	return d
}

func parseDeadlockTxn(no int64, body string) DeadlockTxn {
	t := DeadlockTxn{No: no}
	if m := activeRe.FindStringSubmatch(body); m != nil {
		t.TrxID, t.ActiveSecs = strings.TrimRight(m[1], ","), float64(atoi(m[2]))
	}
	if m := rowLocksRe.FindStringSubmatch(body); m != nil {
		t.RowsLocked, t.Undo = m[1], m[2]
	}
	if m := threadRe.FindStringSubmatchIndex(body); m != nil {
		t.Thread = atoi(body[m[2]:m[3]])
		if f := strings.Fields(body[m[4]:m[5]]); len(f) > 0 {
			t.Host = f[0]
			if len(f) > 2 && net.ParseIP(f[1]) != nil { // 호스트 이름을 찾은 접속은 "이름 IP 사용자"
				f = f[1:]
			}
			if len(f) > 1 {
				t.User = f[1]
			}
		}
		t.Query = grid.OneLine(body[m[1]:]) // 스레드 정보 줄 다음이 문장이다
	}
	return t
}
