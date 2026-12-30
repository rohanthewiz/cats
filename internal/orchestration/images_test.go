//go:build ghostty

package orchestration

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rohanthewiz/cats/internal/terminal"
)

// The last picture leaving a pane has to reach the client as an empty list. A
// null would decode as "nothing to say about pictures", and leave it on screen.
func TestFrameImagesOnTheWire(t *testing.T) {
	with := &terminal.Snapshot{Images: []terminal.ImagePlacement{{ID: 1, Key: "k", W: 2, H: 1, SrcX: 3, SrcW: 4, SrcH: 5}}}
	without := &terminal.Snapshot{}
	for _, tc := range []struct {
		name      string
		cur, prev *terminal.Snapshot
		want      string
	}{
		{"full, none", without, nil, ""},
		{"full, one", with, nil, `"images":[{"id":1,"key":"k","x":0,"y":0,"w":2,"h":1,"src":[3,0,4,5]}]`},
		{"unchanged", with, with, ""},
		{"gone", without, with, `"images":[]`},
	} {
		b, err := json.Marshal(Frame{Images: frameImages(tc.cur, tc.prev)})
		if err != nil {
			t.Fatal(err)
		}
		if tc.want == "" && strings.Contains(string(b), "images") || !strings.Contains(string(b), tc.want) {
			t.Errorf("%s: %s", tc.name, b)
		}
	}
}

// A picture from a program's output to a client that asks for it: placed by a
// frame, fetched in several parts, and the same pixels at the other end.
func TestHostServesImages(t *testing.T) {
	c := startTestHost(t)

	// Noise, so that it stays bigger than one chunk as a PNG.
	const w, h = 500, 400
	pix := make([]byte, w*h*3)
	rand.New(rand.NewSource(3)).Read(pix)
	var out strings.Builder
	data := base64.StdEncoding.EncodeToString(pix)
	for first := true; data != ""; first = false {
		part := data[:min(4096, len(data))]
		data = data[len(part):]
		control := "m=1"
		if data == "" {
			control = "m=0"
		}
		if first {
			control = fmt.Sprintf("a=T,q=2,f=24,i=9,s=%d,v=%d,C=1,", w, h) + control
		}
		out.WriteString("\x1b_G" + control + ";" + part + "\x1b\\")
	}
	file := filepath.Join(t.TempDir(), "picture")
	if err := os.WriteFile(file, []byte(out.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	cp := NewCreatePane(4, 80, 24)
	cp.CellWidthPx, cp.CellHeightPx = 10, 20
	cp.Command = "/bin/sh"
	cp.Args = []string{"-c", `cat "$0"; sleep 30`, file}
	if err := WriteMessage(c, cp); err != nil {
		t.Fatal(err)
	}

	next := func(want MessageType, into any) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if typ, payload := readEvent(t, c); typ == want {
				if err := json.Unmarshal(payload, into); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		t.Fatalf("no %s", want)
	}
	var placed ImagePlacement
	for placed.Key == "" {
		var ev PaneFrame
		next(MsgPaneFrame, &ev)
		if ev.Frame.Images != nil && len(*ev.Frame.Images) == 1 {
			placed = (*ev.Frame.Images)[0]
		}
	}
	// The cell size it was created with: 500×400 pixels of 10×20 cells.
	if placed.ID != 9 || placed.W != 50 || placed.H != 20 || placed.Src != nil {
		t.Fatalf("placement = %+v", placed)
	}

	if err := WriteMessage(c, NewRequestImage(77, 4, placed.Key)); err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	parts := 0
	for more := true; more; parts++ {
		var ev ImageData
		next(MsgImageData, &ev)
		if ev.ID != 77 || ev.Error != "" {
			t.Fatalf("image_data = id %d, error %q", ev.ID, ev.Error)
		}
		got.Write(ev.Data)
		more = ev.More
	}
	if parts < 2 {
		t.Errorf("sent in %d part", parts)
	}
	img, err := png.Decode(&got)
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != w || img.Bounds().Dy() != h {
		t.Fatalf("size = %v", img.Bounds())
	}
	for _, i := range []int{0, 12_345, w*h - 1} {
		r, g, b, _ := img.At(i%w, i/w).RGBA()
		if [3]byte{byte(r >> 8), byte(g >> 8), byte(b >> 8)} != [3]byte(pix[i*3:i*3+3]) {
			t.Fatalf("pixel %d differs", i)
		}
	}

	for _, bad := range []struct {
		pane uint32
		key  string
		want string
	}{{4, "nonsense", ErrImageGone}, {99, placed.Key, ErrNoSuchPane}} {
		if err := WriteMessage(c, NewRequestImage(78, bad.pane, bad.key)); err != nil {
			t.Fatal(err)
		}
		var ev ImageData
		next(MsgImageData, &ev)
		if ev.ID != 78 || ev.Error != bad.want || ev.More {
			t.Fatalf("pane %d key %s: %+v", bad.pane, bad.key, ev)
		}
	}
}

// The program sees the cell size too, on its own terminal: that is where icat and
// its like look before they scale a picture.
func TestWinsizeCarriesPixels(t *testing.T) {
	if ws := winsize(80, 24, 10, 20); ws.X != 800 || ws.Y != 480 || ws.Cols != 80 || ws.Rows != 24 {
		t.Fatalf("winsize = %+v", ws)
	}
	if ws := winsize(500, 200, 512, 512); ws.X != 65535 || ws.Y != 65535 {
		t.Fatalf("a size past 16 bits wrapped: %+v", ws)
	}
}
