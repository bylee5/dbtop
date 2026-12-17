package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/pflag"
)

// Tool은 명령행 프로그램 하나의 정의다. Main이 공통 흐름을 맡는다.
type Tool struct {
	Spec       *Spec
	Version    string
	UsageHead  string
	UsageTail  string
	ConfigHelp string                             // --config 설명의 기본값 부분
	Flags      func(*pflag.FlagSet)               // 도구만의 옵션
	Load       func(path string) (*Loaded, error) // 옵션을 검사하고 설정 파일을 읽는다
	// Friendly는 흔한 접속 실패를 짧고 조치 가능한 메시지로 바꾼다.
	Friendly func(server string, err error) string
}

// Loaded는 설정 파일의 공통 값과 접속 함수다.
type Loaded struct {
	Interval float64
	Mode     byte
	Idle     bool
	List     string // --list 출력
	// Open은 대상을 정하고 수집기를 만든다.
	Open func(ctx context.Context, names, groups []string) ([]Opened, error)
}

type Opened struct {
	Name   string
	C      Collector
	Err    error // 시작할 때의 접속 오류
	Probed bool  // 이미 접속해 봤다
}

func Warnf(format string, args ...any) { fmt.Fprintf(os.Stderr, "warning: "+format+"\n", args...) }

// Dedup은 같은 이름의 대상을 한 번만 남긴다.
func Dedup(list []Opened) []Opened {
	var out []Opened
	seen := map[string]bool{}
	for _, o := range list {
		if seen[o.Name] {
			o.C.Close()
			continue
		}
		seen[o.Name] = true
		out = append(out, o)
	}
	return out
}

// Main은 종료 코드를 돌려준다.
func Main(t *Tool, args []string) int {
	fail := func(code int, format string, a ...any) int {
		fmt.Fprintf(os.Stderr, "error: "+format+"\n", a...)
		return code
	}
	var o struct {
		groups                               []string
		config, mode                         string
		list, idle, batch, version, showHelp bool
		interval                             float64
		count                                int
	}
	var modes []string
	for _, m := range t.Spec.Modes {
		modes = append(modes, string(m.Key))
	}
	f := pflag.NewFlagSet(t.Spec.Name, pflag.ContinueOnError)
	f.SortFlags = false
	f.Usage = func() {}
	f.StringArrayVarP(&o.groups, "group", "g", nil, "monitor every server in a config group (repeatable)")
	f.StringVar(&o.config, "config", "", "config file ("+t.ConfigHelp+")")
	f.BoolVar(&o.list, "list", false, "list servers from the config file and exit")
	f.Float64VarP(&o.interval, "interval", "i", 2, "refresh interval in seconds")
	f.StringVarP(&o.mode, "mode", "m", "", fmt.Sprintf("start mode: %s (default %c; %c for several servers)",
		strings.Join(modes, " "), t.Spec.Default, t.Spec.Overview))
	t.Flags(f)
	f.BoolVar(&o.idle, "idle", false, "start with idle sessions / inactive rows shown")
	f.BoolVarP(&o.batch, "batch", "b", false, "non-interactive mode: tab-separated output instead of the TUI")
	f.IntVarP(&o.count, "count", "c", 1, "batch iterations (0 = forever)")
	f.BoolVarP(&o.version, "version", "V", false, "show the version and exit")
	f.BoolVarP(&o.showHelp, "help", "h", false, "show this help and exit")
	if err := f.Parse(args); err != nil {
		return fail(2, "%v (see --help)", err)
	}
	switch {
	case o.showHelp:
		const boolHint = "[=true|false]"
		fmt.Print(t.UsageHead, strings.ReplaceAll(f.FlagUsages(), boolHint, strings.Repeat(" ", len(boolHint))), t.UsageTail)
		return 0
	case o.version:
		fmt.Println(t.Spec.Name, t.Version)
		return 0
	}
	var mode byte
	var err error
	if o.mode != "" {
		if mode, err = t.Spec.ParseMode(o.mode); err != nil {
			return fail(2, "--mode: %v", err)
		}
	}
	cfg, err := t.Load(o.config)
	if err != nil {
		return fail(2, "%v", err)
	}
	if o.list {
		fmt.Println(cfg.List)
		return 0
	}
	if !f.Changed("interval") && cfg.Interval != 0 {
		o.interval = cfg.Interval
	}
	if !ValidInterval(o.interval) {
		return fail(2, "--interval must be between 0.1 and 3600 seconds")
	}
	if o.count < 0 {
		return fail(2, "--count must be 0 or more")
	}
	if !f.Changed("idle") {
		o.idle = cfg.Idle
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// 파이프가 닫히면(예: | head) 시그널로 죽지 않고 쓰기 오류로 받는다.
	signal.Ignore(syscall.SIGPIPE)

	list, err := cfg.Open(ctx, f.Args(), o.groups)
	if ctx.Err() != nil { // 비밀번호 입력이나 접속 중 취소
		for _, s := range list {
			s.C.Close()
		}
		return 130
	}
	if err != nil {
		return fail(2, "%v", err)
	}
	names, cs := make([]string, len(list)), make([]Collector, len(list))
	for i, s := range list {
		names[i], cs[i] = s.Name, s.C
	}
	closeAll := func() {
		for _, c := range cs {
			c.Close()
		}
	}

	if mode == 0 {
		mode = cfg.Mode
	}
	if mode == 0 {
		mode = t.Spec.Default
		if len(list) > 1 {
			mode = t.Spec.Overview
		}
	}
	// 서버가 하나뿐이면 접속할 수 없을 때 명확한 메시지와 함께 바로 종료한다.
	// 여러 대일 때는 죽은 서버가 있어도 시작하고, 화면에 DOWN으로 표시한 뒤 계속 재시도한다.
	if len(list) == 1 || (o.batch && mode != t.Spec.Overview) {
		first := list[0]
		if !first.Probed {
			first.Err = first.C.Ping(ctx)
		}
		if ctx.Err() != nil {
			closeAll()
			return 130
		}
		if first.Err != nil {
			closeAll()
			return fail(1, "%s", t.Friendly(first.Name, first.Err))
		}
	}

	app := NewApp(t.Spec, names, mode, o.interval, o.idle)
	if !o.batch {
		if err := RunTUI(ctx, app, cs); err != nil { // 수집기는 RunTUI가 닫는다
			return fail(1, "%v", err)
		}
		return 0
	}

	defer closeAll()
	if mode == t.Spec.Overview {
		err = RunBatchOverview(ctx, os.Stdout, app, cs, o.count)
	} else {
		if len(list) > 1 {
			fmt.Fprintf(os.Stderr, "note: batch mode %c shows the first server only (%s); use -m %c for all servers\n",
				mode, names[0], t.Spec.Overview)
		}
		err = RunBatch(ctx, os.Stdout, app, cs[0], o.count)
	}
	var pathErr *os.PathError
	switch {
	case err == nil:
		return 0
	case ctx.Err() != nil:
		return 130
	case errors.As(err, &pathErr) && pathErr.Op == "write": // 출력 파이프가 닫혔다
		return 0
	}
	return fail(1, "%v", err)
}
