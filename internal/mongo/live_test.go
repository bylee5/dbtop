package mongo

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"dbtop/internal/core"
)

// MONGODBTOP_TEST_URI를 주면 실서버의 모든 모드를 수집해 본다 (읽기만 한다).
func TestLiveAllModes(t *testing.T) {
	uri := os.Getenv("MONGODBTOP_TEST_URI")
	if uri == "" {
		t.Skip("MONGODBTOP_TEST_URI is not set")
	}
	c, app := fakeCollector(t, ConnectOpts{URI: uri}), core.NewApp(Spec, []string{"live"}, Queries, 2, true)
	for range 2 {
		for _, m := range Spec.Modes {
			snap, err := c.Collect(context.Background(), m.Key, true)
			if err != nil {
				t.Errorf("%c: %v", m.Key, err)
				continue
			}
			app.Mode = m.Key
			app.Cur().Apply(snap)
			tb := app.Table()
			t.Logf("%c %s\n%s", m.Key, tb.Title, tb.TSV(true))
		}
		time.Sleep(time.Second)
	}
}

// 명령행부터 batch 출력까지 전체 경로를 가짜 서버로 확인한다.
func TestBatchCLI(t *testing.T) {
	f := startFake(t, &fakeServer{answer: basicAnswer})
	t.Setenv("MONGODBTOP_CONFIG", writeFile(t, "[server:one]\nuri = mongodb://"+f.addr+"\n"))
	run := func(args ...string) (int, string) {
		old := os.Stdout
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout = w
		done := make(chan string)
		go func() { b, _ := io.ReadAll(r); done <- string(b) }()
		code := Main(args)
		os.Stdout = old
		w.Close()
		return code, <-done
	}
	for mode, want := range map[string]string{"Q": "\n7\t", "T": "0 open transactions", "L": "0 operations waiting", "C": "Command\tRate/s",
		"S": "Time\tins", "B": "cache size (max)", "R": "replica set rs0", "D": "b (error: Unauthorized", "A": "\none\tstandalone\t"} {
		if code, out := run("one", "-b", "-m", mode, "-i", "0.1"); code != 0 || !strings.Contains(out, want) {
			t.Errorf("%s: exit %d\n%s", mode, code, out)
		}
	}
	if code, _ := run("one", "-b", "-m", "O", "-i", "0.1"); code != 1 {
		t.Error("top must fail here:", code)
	}
}
