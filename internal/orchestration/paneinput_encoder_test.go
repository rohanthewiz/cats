//go:build ghostty

package orchestration_test

import (
	"testing"

	"github.com/rohanthewiz/cats/internal/browserproto"
	"github.com/rohanthewiz/cats/internal/inputenc"
	"github.com/rohanthewiz/cats/internal/orchestration"
	"github.com/rohanthewiz/cats/internal/terminal"
)

// TestEncoderReportsClassifyAsDroppable runs the real encoder's mouse output
// through the input queue's backpressure classifier, in every mouse format a
// pane can request. The classifier only sees bytes, so it has to agree with
// the encoder about what a wheel or buttonless-motion report looks like in
// each format. TestIsDroppable pins hand-written bytes; this pins the bytes
// libghostty actually writes, so a change to the encoder (a new format, a
// different coordinate spelling) that the classifier does not follow fails
// here rather than silently making wheel input lossless again.
//
// Any-motion tracking is used throughout because it is the one mode that
// reports every event below, buttonless motion included.
func TestEncoderReportsClassifyAsDroppable(t *testing.T) {
	formats := []struct {
		name string
		enc  terminal.MouseEncoding
	}{
		{"X10", terminal.MouseEncodingDefault},
		{"UTF-8", terminal.MouseEncodingUTF8},
		{"SGR", terminal.MouseEncodingSGR},
	}
	ev := func(kind string, btn uint8, x uint16, dx, dy int, mods uint8) browserproto.Mouse {
		return browserproto.Mouse{T: browserproto.MsgMouse, Pane: 1, X: x, Y: 8,
			Btn: btn, Kind: kind, Mods: mods, DX: dx, DY: dy}
	}
	events := []struct {
		name string
		m    browserproto.Mouse
		want bool
	}{
		// Several lines in one event become several reports in one chunk,
		// which is the shape a free-spinning wheel produces.
		{"wheel down three lines", ev(browserproto.MouseWheel, browserproto.BtnNone, 4, 0, 3, 0), true},
		// Column 200 is past 94, where the legacy forms' coordinate bytes
		// leave ASCII (one raw byte in X10, a two-byte rune in UTF-8).
		{"wheel up at a wide column", ev(browserproto.MouseWheel, browserproto.BtnNone, 200, 0, -2, 0), true},
		{"wheel right with ctrl", ev(browserproto.MouseWheel, browserproto.BtnNone, 4, 1, 0, browserproto.ModCtrl), true},
		{"buttonless move", ev(browserproto.MouseMove, browserproto.BtnNone, 4, 0, 0, 0), true},
		{"buttonless move at a wide column", ev(browserproto.MouseMove, browserproto.BtnNone, 200, 0, 0, 0), true},
		{"left press", ev(browserproto.MouseDown, browserproto.BtnLeft, 4, 0, 0, 0), false},
		{"left drag", ev(browserproto.MouseMove, browserproto.BtnLeft, 4, 0, 0, 0), false},
		{"left release", ev(browserproto.MouseUp, browserproto.BtnLeft, 4, 0, 0, 0), false},
		{"left release at a wide column", ev(browserproto.MouseUp, browserproto.BtnLeft, 200, 0, 0, 0), false},
	}
	for _, f := range formats {
		for _, tc := range events {
			t.Run(f.name+"/"+tc.name, func(t *testing.T) {
				e, err := inputenc.New()
				if err != nil {
					t.Fatalf("inputenc.New: %v", err)
				}
				defer e.Close()
				e.SetModes(terminal.InputModes{MouseMode: terminal.MouseAnyMotion, MouseEncoding: f.enc})
				out, err := e.Mouse(tc.m)
				if err != nil {
					t.Fatalf("Mouse: %v", err)
				}
				if len(out) == 0 {
					t.Fatal("encoder wrote nothing; the case tests no bytes")
				}
				if got := orchestration.IsDroppable(out); got != tc.want {
					t.Errorf("IsDroppable(%q) = %v, want %v", out, got, tc.want)
				}
			})
		}
	}
}
