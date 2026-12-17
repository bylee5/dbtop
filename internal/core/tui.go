package core

import (
	"context"
	"time"

	"github.com/gdamore/tcell/v2"
)

var colors = map[string]tcell.Color{
	"black": tcell.PaletteColor(0), "red": tcell.PaletteColor(1), "green": tcell.PaletteColor(2),
	"yellow": tcell.PaletteColor(3), "blue": tcell.PaletteColor(4), "magenta": tcell.PaletteColor(5),
	"cyan": tcell.PaletteColor(6), "white": tcell.PaletteColor(7), "gray": tcell.PaletteColor(7),
	"darkgray": tcell.PaletteColor(8),
}

func tcellStyle(s Style, ncolors int) tcell.Style {
	st := tcell.StyleDefault.Bold(s.Bold).Underline(s.Underline).Reverse(s.Reverse)
	fg, bg := colors[s.Fg], colors[s.Bg] // 없는 이름(기본색)은 ColorDefault
	if ncolors < 16 {                    // 8색 터미널에는 darkgray가 없다
		if s.Fg == "darkgray" {
			fg, st = colors["white"], st.Dim(true)
		}
		if s.Bg == "darkgray" {
			bg = colors["blue"]
		}
	}
	return st.Foreground(fg).Background(bg)
}

func blit(scr tcell.Screen, buf *Buffer) {
	n := scr.Colors()
	for y, row := range buf.cells {
		for x, c := range row {
			if c.ch != 0 {
				scr.SetContent(x, y, c.ch, nil, tcellStyle(c.style, n))
			}
		}
	}
	scr.Show()
}

var specialKeys = map[tcell.Key]string{
	tcell.KeyUp: "UP", tcell.KeyDown: "DOWN", tcell.KeyLeft: "LEFT", tcell.KeyRight: "RIGHT",
	tcell.KeyPgUp: "PGUP", tcell.KeyPgDn: "PGDN", tcell.KeyHome: "HOME", tcell.KeyEnd: "END",
	tcell.KeyEnter: "ENTER", tcell.KeyBackspace: "BACKSPACE", tcell.KeyBackspace2: "BACKSPACE",
	tcell.KeyTab: "TAB", tcell.KeyBacktab: "BTAB", tcell.KeyEscape: "ESC", tcell.KeyF1: "F1",
	tcell.KeyCtrlC: "CTRL_C",
}

func mapKey(ev *tcell.EventKey) string {
	if ev.Key() == tcell.KeyRune {
		if ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == tcell.ModCtrl || !printable(string(ev.Rune())) {
			return ""
		}
		return string(ev.Rune())
	}
	return specialKeys[ev.Key()]
}

// RunTUI는 종료 키를 누를 때까지 화면을 돌린다. 수집기는 끝날 때 닫힌다.
func RunTUI(ctx context.Context, a *App, cs []Collector) error {
	scr, err := tcell.NewScreen()
	if err == nil {
		err = scr.Init()
	}
	if err != nil {
		for _, c := range cs {
			c.Close()
		}
		return err
	}
	defer scr.Fini()
	return runLoop(ctx, scr, a, cs)
}

func runLoop(ctx context.Context, scr tcell.Screen, a *App, cs []Collector) error {
	scr.HideCursor()
	w := StartWorker(ctx, a.Spec, cs, a.Settings())
	defer w.Stop()

	events, quit := make(chan tcell.Event, 32), make(chan struct{})
	defer close(quit)
	go scr.ChannelEvents(events, quit)
	// 알림 메시지가 사라지도록 최소 500ms마다 다시 그린다.
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()

	ui := &UIState{}
	for {
		width, height := scr.Size()
		buf := NewBuffer(width, height)
		Draw(a, buf, ui)
		blit(scr, buf)

		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		case m := <-w.Messages():
			a.OnMessage(m)
		case ev, ok := <-events:
			if !ok || onEvent(scr, a, w, ev) {
				return nil
			}
		}
		// 밀려 있는 것은 한 번에 처리하고 그린다.
		for more := true; more; {
			select {
			case m := <-w.Messages():
				a.OnMessage(m)
			case ev, ok := <-events:
				if !ok || onEvent(scr, a, w, ev) {
					return nil
				}
			default:
				more = false
			}
		}
	}
}

// onEvent는 종료해야 하면 true.
func onEvent(scr tcell.Screen, a *App, w *Worker, ev tcell.Event) bool {
	switch e := ev.(type) {
	case *tcell.EventResize:
		scr.Sync()
	case *tcell.EventKey:
		key := mapKey(e)
		if key == "" {
			return false
		}
		act := a.HandleKey(key)
		switch act.Kind {
		case ActQuit:
			return true
		case ActSettings:
			w.Update(a.Settings())
		case ActCommand:
			w.Command(act.Command)
		}
	}
	return false
}
