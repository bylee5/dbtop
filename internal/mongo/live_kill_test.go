package mongo

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"dbtop/internal/core"

	"go.mongodb.org/mongo-driver/v2/bson"
	mongodb "go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// 레플리카셋의 프라이머리에 락 대기와 긴 쿼리를 만들고, 화면에 보이는지와 k 키로 종료되는지 확인한다.
// 데이터베이스를 만들었다 지우고 테스트가 직접 연 작업만 종료한다.
//
//	MONGODBTOP_TEST_WRITE_URI="mongodb://127.0.0.1:27017" go test ./internal/mongo -run LiveKill -v
func TestLiveKill(t *testing.T) {
	uri := os.Getenv("MONGODBTOP_TEST_WRITE_URI")
	if uri == "" {
		t.Skip("MONGODBTOP_TEST_WRITE_URI is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cl, err := mongodb.Connect(options.Client().ApplyURI(uri).SetDirect(true).SetAppName("dbtop-live"))
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Disconnect(context.Background())
	db := cl.Database(fmt.Sprintf("dbtop_live_%d", os.Getpid()))
	defer db.Drop(context.Background())
	if _, err := db.Collection("t").InsertMany(ctx, []any{bson.D{{Key: "_id", Value: 1}}, bson.D{{Key: "_id", Value: 2}}}); err != nil {
		t.Fatal(err)
	}

	c, app := fakeCollector(t, ConnectOpts{URI: uri}), core.NewApp(Spec, []string{"live"}, Queries, 1, false)
	// kill은 mode의 표에서 text가 들어 있는 줄을 찾아 k, y를 누르고 종료 명령까지 보낸다.
	kill := func(mode byte, prompt string, text ...string) {
		t.Helper()
		app.Mode = mode
		for range 100 {
			snap, err := c.Collect(ctx, mode, false)
			if err != nil {
				t.Fatal(err)
			}
			app.Cur().Apply(snap)
			tb := app.Table()
		rows:
			for i, r := range tb.Rows {
				line := ""
				for _, cell := range r.Cells {
					line += cell.Text + "\t"
				}
				for _, s := range text {
					if !strings.Contains(line, s) {
						continue rows
					}
				}
				t.Logf("%c %s", mode, line)
				app.Selected = i
				app.HandleKey("k")
				if p, ok := app.Input.(core.Prompt); !ok || !strings.HasPrefix(p.Label, prompt) {
					t.Fatalf("prompt: %+v", app.Input)
				}
				app.HandleKey("n")
				note, err := c.Kill(ctx, *r.Kill)
				if err != nil {
					t.Fatal(err)
				}
				t.Log(note)
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("%c: no row with %q:\n%s", mode, text, app.Table().TSV(true))
	}

	// 트랜잭션이 컬렉션의 의도 락을 잡고 있으면 drop은 배타 락을 기다린다
	sess, err := cl.StartSession()
	if err != nil {
		t.Fatal(err)
	}
	defer sess.EndSession(context.Background())
	if err := sess.StartTransaction(); err != nil {
		t.Fatal(err)
	}
	sctx := mongodb.NewSessionContext(ctx, sess)
	if _, err := db.Collection("t").UpdateByID(sctx, 1, bson.D{{Key: "$set", Value: bson.D{{Key: "v", Value: 1}}}}); err != nil {
		t.Fatal(err)
	}
	dropped := make(chan error, 1)
	go func() { dropped <- db.Collection("t").Drop(ctx) }()
	kill(Locks, "Kill operation", "dbtop_live_", "lock", `"drop":"t"`)
	if err := <-dropped; err == nil || !strings.Contains(err.Error(), "Interrupted") {
		t.Error("the waiting drop must be interrupted:", err)
	}
	kill(Transactions, "Kill session", "INACTIVE", "dbtop-live")
	if err := sess.CommitTransaction(ctx); err == nil {
		t.Error("the killed transaction must not commit")
	} else {
		t.Log("commit:", err)
	}

	slow := make(chan error, 1)
	go func() {
		slow <- db.Collection("t").FindOne(ctx, bson.D{{Key: "$where", Value: "sleep(20000) || true"}}).Err()
	}()
	kill(Queries, "Kill operation", "dbtop-live", "$where")
	if err := <-slow; err == nil || !strings.Contains(err.Error(), "Interrupted") {
		t.Error("the slow query must be interrupted:", err)
	}
}
