//go:build ghostty

package terminal

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"slices"
	"strings"
	"testing"
)

// kitty is one graphics command.
func kitty(control string, data []byte) string {
	return "\x1b_G" + control + ";" + base64.StdEncoding.EncodeToString(data) + "\x1b\\"
}

// rgb is a w×h image of one colour, as f=24 pixels.
func rgb(w, h int, c byte) []byte { return bytes.Repeat([]byte{c, c, c}, w*h) }

func imageTerm(t *testing.T, opts ...Option) Emulator {
	t.Helper()
	e, err := New(20, 6, append([]Option{WithCellPixels(10, 20)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

func write(t *testing.T, e Emulator, s string) {
	t.Helper()
	if _, err := e.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
}

func images(t *testing.T, e Emulator) []ImagePlacement {
	t.Helper()
	s, err := e.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	return s.Images
}

func TestSnapshotListsImages(t *testing.T) {
	e := imageTerm(t)
	if got := images(t, e); got != nil {
		t.Fatalf("a fresh terminal has images: %+v", got)
	}

	// 30×40 pixels at 10×20 a cell is 3 columns by 2 rows, 5 pixels into the
	// cell at column 4, row 2.
	write(t, e, "\x1b[3;5H"+kitty("a=T,f=24,i=7,s=30,v=40,X=5,z=-3,C=1", rgb(30, 40, 9)))
	got := images(t, e)
	if len(got) != 1 {
		t.Fatalf("images = %+v", got)
	}
	want := ImagePlacement{ID: 7, Key: got[0].Key, X: 4.5, Y: 2, W: 3, H: 2, Z: -3}
	if got[0] != want || want.Key == "" {
		t.Fatalf("got  %+v\nwant %+v", got[0], want)
	}

	img, ok := e.Image(want.Key)
	if !ok || img.Width != 30 || img.Height != 40 || img.Format != ImageRGB || !bytes.Equal(img.Pix, rgb(30, 40, 9)) {
		t.Fatalf("Image: ok=%v %+v", ok, img)
	}
	if _, ok := e.Image("nonsense"); ok {
		t.Fatal("found an image nobody sent")
	}

	// Part of it, scaled to a size in cells.
	write(t, e, kitty("a=p,i=7,p=2,x=10,y=0,w=20,h=40,c=8,r=1,z=1,C=1", nil))
	got = images(t, e)
	if len(got) != 2 {
		t.Fatalf("images = %+v", got)
	}
	if p := got[1]; p.W != 8 || p.H != 1 || p.SrcX != 10 || p.SrcW != 20 || p.SrcH != 40 || p.Z != 1 {
		t.Fatalf("scaled part = %+v", p)
	}

	write(t, e, "\x1b_Ga=d\x1b\\")
	if got := images(t, e); len(got) != 0 {
		t.Fatalf("still there after a delete: %+v", got)
	}
	if _, ok := e.Image(want.Key); ok {
		t.Fatal("pixels still served after the picture left the screen")
	}
}

// Images move with the text they were put on: up as output scrolls, off the top
// into history, and back down when the viewport goes there.
func TestImagesScrollWithTheText(t *testing.T) {
	e := imageTerm(t)
	write(t, e, kitty("a=T,f=24,i=1,s=10,v=40,C=1", rgb(10, 40, 1))+strings.Repeat("\r\n", 6))
	if got := images(t, e); len(got) != 1 || got[0].Y != -1 {
		t.Fatalf("one row scrolled off: %+v", got)
	}
	write(t, e, "\r\n")
	if got := images(t, e); len(got) != 0 {
		t.Fatalf("scrolled out of view but listed: %+v", got)
	}
	if err := e.Scroll(-2); err != nil {
		t.Fatal(err)
	}
	if got := images(t, e); len(got) != 1 || got[0].Y != 0 {
		t.Fatalf("scrolled back: %+v", got)
	}
}

func TestImageKeyFollowsThePixels(t *testing.T) {
	e := imageTerm(t)
	send := func(c byte) ImagePlacement {
		t.Helper()
		write(t, e, "\x1b[H"+kitty("a=T,f=24,i=1,s=10,v=20,C=1", rgb(10, 20, c)))
		got := images(t, e)
		// One placement however many times it is sent.
		if len(got) != 1 {
			t.Fatalf("images = %+v", got)
		}
		return got[0]
	}
	first, second, again := send(1), send(2), send(1)
	if first.Key == second.Key {
		t.Fatal("new pixels under the same id kept the old key")
	}
	if first.Key != again.Key {
		t.Fatal("the same pixels sent again got a new key")
	}
	if img, ok := e.Image(again.Key); !ok || img.Pix[0] != 1 {
		t.Fatalf("Image after a resend: ok=%v", ok)
	}
	if _, ok := e.Image(second.Key); ok {
		t.Fatal("replaced pixels are still served")
	}
}

func TestImagePNG(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 10, 20))
	src.Set(3, 0, color.NRGBA{200, 100, 50, 128})
	var file bytes.Buffer
	if err := png.Encode(&file, src); err != nil {
		t.Fatal(err)
	}

	var replies strings.Builder
	e := imageTerm(t, WithWritePTY(func(d []byte) { replies.Write(d) }))
	write(t, e, kitty("a=T,f=100,i=5,C=1", file.Bytes()))
	got := images(t, e)
	if len(got) != 1 {
		t.Fatalf("images = %+v, replies %q", got, replies.String())
	}
	img, ok := e.Image(got[0].Key)
	if !ok || img.Format != ImageRGBA || !bytes.Equal(img.Pix, src.Pix) {
		t.Fatal("the PNG's pixels did not survive")
	}

	// A header that promises 10,000 × 10,000 pixels, on a file of 100 bytes. It
	// has to be refused for the size, before there is a buffer to hold it.
	huge := slices.Clone(file.Bytes())
	binary.BigEndian.PutUint32(huge[16:], 10_000)
	binary.BigEndian.PutUint32(huge[20:], 10_000)
	binary.BigEndian.PutUint32(huge[29:], crc32.ChecksumIEEE(huge[12:29]))
	if _, err := decodePNG(huge); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("decodePNG of a huge header: %v", err)
	}
	replies.Reset()
	write(t, e, kitty("a=t,f=100,i=6", huge))
	if !strings.Contains(replies.String(), "i=6") || strings.Contains(replies.String(), "OK") {
		t.Fatalf("reply to a refused PNG = %q", replies.String())
	}
}

// What a program finds out about the terminal before it sends a picture.
func TestImageQueries(t *testing.T) {
	var replies strings.Builder
	e := imageTerm(t, WithWritePTY(func(d []byte) { replies.Write(d) }))
	ask := func(q string) string {
		replies.Reset()
		write(t, e, q)
		return replies.String()
	}
	if got := ask(kitty("a=q,i=31,s=1,v=1,f=24", rgb(1, 1, 0))); got != "\x1b_Gi=31;OK\x1b\\" {
		t.Errorf("support query: %q", got)
	}
	// Not from a file, whoever asks: see setupImages.
	if got := ask(kitty("a=q,i=32,s=1,v=1,f=24,t=f", []byte("/etc/hosts"))); got == "" || strings.Contains(got, "OK") {
		t.Errorf("file query: %q", got)
	}
	if got := ask("\x1b[14t"); got != "\x1b[4;120;200t" {
		t.Errorf("text area in pixels: %q", got)
	}
	if got := ask("\x1b[16t"); got != "\x1b[6;20;10t" {
		t.Errorf("cell in pixels: %q", got)
	}
	if err := e.Resize(30, 6, 12, 24); err != nil {
		t.Fatal(err)
	}
	if got := ask("\x1b[16t"); got != "\x1b[6;24;12t" {
		t.Errorf("cell in pixels after a resize: %q", got)
	}
	if err := e.Resize(40, 6, 0, 0); err != nil {
		t.Fatal(err)
	}
	if got := ask("\x1b[18t\x1b[16t"); got != "\x1b[8;6;40t\x1b[6;24;12t" {
		t.Errorf("a resize that gave no cell size: %q", got)
	}
}

func TestUnicodePlaceholders(t *testing.T) {
	e := imageTerm(t)
	// Image 0x01020304 as a virtual placement of 4×2 cells: its low bytes are the
	// text's RGB colour, its high byte the third mark.
	const id = 0x01020304
	write(t, e, kitty(fmt.Sprintf("a=T,U=1,q=2,f=24,i=%d,s=40,v=40,c=4,r=2", id), rgb(40, 40, 5)))
	if got := images(t, e); len(got) != 0 {
		t.Fatalf("a virtual placement showed without any cells: %+v", got)
	}
	draw := func(row, col int) {
		write(t, e, "\x1b[38;2;2;3;4m")
		for r := range 2 {
			write(t, e, fmt.Sprintf("\x1b[%d;%dH", row+r+1, col+1))
			for c := range 4 {
				write(t, e, marks(r, c, 1))
			}
		}
		write(t, e, "\x1b[m")
	}
	draw(1, 3)
	snap, err := e.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Images) != 1 {
		t.Fatalf("images = %+v", snap.Images)
	}
	want := ImagePlacement{ID: id, Key: snap.Images[0].Key, X: 3, Y: 1, W: 4, H: 2, Z: placeholderZ}
	if snap.Images[0] != want {
		t.Fatalf("got  %+v\nwant %+v", snap.Images[0], want)
	}
	if c := snap.At(3, 1); c.Rune != "" {
		t.Errorf("the placeholder is still in the cell: %q", c.Rune)
	}

	// Nothing written: the rows come from the cache, and so must the picture.
	if got := images(t, e); len(got) != 1 || got[0] != want {
		t.Fatalf("second snapshot: %+v", got)
	}
	// Text over one corner takes that corner out, and only that.
	write(t, e, "\x1b[2;4Hx")
	if got := images(t, e); len(got) != 2 {
		t.Fatalf("with a corner covered: %+v", got)
	}
	write(t, e, "\x1b[2J")
	if got := images(t, e); len(got) != 0 {
		t.Fatalf("after a clear: %+v", got)
	}
}

// A pane can't hold more than its share, and a reset doesn't change that.
func TestImageStorageIsBounded(t *testing.T) {
	var replies strings.Builder
	e := imageTerm(t, WithWritePTY(func(d []byte) { replies.Write(d) }))
	// Black, and compressed: a few hundred KB for tens of MB of pixels, which is
	// also the cheapest way for a program to ask for too much.
	send := func(w, h int) string {
		t.Helper()
		var z bytes.Buffer
		zw := zlib.NewWriter(&z)
		zw.Write(make([]byte, w*h*3))
		zw.Close()
		replies.Reset()
		write(t, e, kitty(fmt.Sprintf("a=t,f=24,o=z,i=1,s=%d,v=%d", w, h), z.Bytes()))
		return replies.String()
	}
	const under, over = maxImageBytes / 3 / 10_000, maxImageBytes/3/10_000 + 1
	for _, when := range []string{"at first", "after a reset"} {
		if got := send(10_000, under); !strings.Contains(got, "OK") {
			t.Fatalf("%s: a picture under the limit was refused: %q", when, got)
		}
		if got := send(10_000, over); got == "" || strings.Contains(got, "OK") {
			t.Fatalf("%s: a picture over the limit was taken: %q", when, got)
		}
		write(t, e, "\x1bc")
	}
	// Each a different size, so each a picture of its own; far more than is kept.
	for i := range maxImagePlacements + 200 {
		write(t, e, "\x1b[H"+kitty(fmt.Sprintf("a=T,f=24,i=%d,s=%d,v=1,C=1,q=2", i+1, i%9+1), rgb(i%9+1, 1, 1)))
	}
	if got := images(t, e); len(got) != maxImagePlacements {
		t.Fatalf("%d placements listed", len(got))
	}
}
