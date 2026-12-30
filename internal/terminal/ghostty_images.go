//go:build ghostty

package terminal

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"hash/maphash"
	"image/png"
	"slices"
	"sync"
	"unsafe"

	libghostty "go.mitchellh.com/libghostty"
	syspng "go.mitchellh.com/libghostty/sys/png"
)

const (
	// maxImageBytes is how many bytes of pixels one screen may hold. The bytes
	// come from whatever runs in the pane, so there has to be a bound, and past
	// it the engine drops the oldest images, starting with those not on screen.
	//
	// 64 MB is two full-window pictures on a large high-density display (3000 ×
	// 2000 × 4 bytes is 24 MB) with room to spare. Kitty and Ghostty allow 320 MB,
	// but they are one window; cats keeps many panes, all in one daemon.
	//
	// Per screen, and a pane has two, main and alternate. The worst a pane can
	// do is fill both and leave an upload unfinished in each, 256 MB. That takes
	// a program that means to, and closing the pane frees it.
	maxImageBytes = 64_000_000

	// maxImageCommandBytes bounds one escape sequence. The protocol says to send
	// pictures in 4096-byte pieces, but not every program does, so it is set for a
	// large PNG sent in one go. libghostty would take 65 MB.
	maxImageCommandBytes = 16 << 20

	// maxImageSide is the engine's own limit on an image's width and height.
	maxImageSide = 10_000
)

// installPNGDecoder gives libghostty a PNG decoder. The library has none of its
// own and answers a PNG with an error until it is given one, and PNG is what
// most programs send. The hook is process-wide and must be in place before any
// terminal is.
var installPNGDecoder = sync.OnceValue(func() error {
	return libghostty.SysSetDecodePng(decodePNG)
})

// decodePNG decodes a PNG that came from a pane.
//
// The header is checked first: a few hundred bytes of PNG can ask for gigabytes
// of pixels, and the engine's own limit is applied to the result, after they
// have been allocated.
func decodePNG(data []byte) (img *libghostty.SysImage, err error) {
	// Called from C, where a panic takes the daemon and every pane with it.
	defer func() {
		if r := recover(); r != nil {
			img, err = nil, fmt.Errorf("terminal: png decoder panicked: %v", r)
		}
	}()
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxImageSide || cfg.Height > maxImageSide ||
		cfg.Width*cfg.Height*4 > maxImageBytes {
		return nil, fmt.Errorf("terminal: png of %dx%d is too large", cfg.Width, cfg.Height)
	}
	return syspng.Decode(data)
}

// setupImages turns Kitty graphics on for a new terminal, with the limits
// above. The library's own defaults are no limit worth the name for storage, and
// no way to read files.
func setupImages(term *libghostty.Terminal) error {
	limit, command := uint64(maxImageBytes), uint(maxImageCommandBytes)
	return errors.Join(
		term.SetKittyImageStorageLimit(&limit),
		term.SetAPCMaxBytesKitty(&command),
		// Only pixels in the escape sequence itself. The protocol can also name a
		// file or a shared memory object for the terminal to read, and delete
		// afterwards. What a pane prints is not always what its user ran (cat of
		// a file someone sent, a remote shell), and it should not be able to make
		// the daemon open paths on this machine. Programs ask before they use
		// these, and send the pixels when told no.
		term.SetKittyImageMediumFile(false),
		term.SetKittyImageMediumTempFile(false),
		term.SetKittyImageMediumSharedMem(false),
	)
}

// imageDataGeneration asks an image for its generation: a number that changes
// when a program sends new pixels under an old id. cats' own addition to the
// vendored libghostty (GHOSTTY_KITTY_IMAGE_DATA_GENERATION), so the Go binding
// has no name for it.
const imageDataGeneration libghostty.KittyGraphicsImageData = 9

// imageMeta is what is kept about an image between snapshots.
type imageMeta struct {
	id            uint32
	width, height uint32
	key           string
}

// imageKeySeed makes the keys unpredictable. Keys name pictures from every pane
// in the page's cache, and with a hash anyone can compute, a program could make a
// picture whose key is that of someone else's.
var imageKeySeed = maphash.MakeSeed()

// images lists the placements on the viewport, lowest first. rows is each
// viewport row's placeholder runs, or nil if there are none.
//
// An error here is not worth losing the text for, so whatever can't be read is
// left out.
func (e *ghosttyEmulator) images(rows [][]placeholderRun) []ImagePlacement {
	kg, err := e.term.KittyGraphics()
	if err != nil {
		return nil
	}
	if err := kg.PlacementIterator(e.pi); err != nil {
		return nil
	}

	// The answer for nearly every pane, on every frame of its life.
	if !e.pi.Next() {
		e.imageMetas = nil
		return nil
	}

	// What this snapshot has looked at, which replaces the last one's when it is
	// done, so nothing is remembered about an image that has left the screen.
	seen := make(map[uint64]imageMeta)
	byID := make(map[uint32]*imageMeta) // nil: no such image
	meta := func(id uint32) *imageMeta {
		m, ok := byID[id]
		if !ok {
			m = e.imageMeta(kg.Image(id), id, seen)
			byID[id] = m
		}
		return m
	}

	// Virtual placements are not on screen themselves. They say what size grid
	// the placeholder cells below are cut from.
	type virtualKey struct{ image, placement uint32 }
	type virtualGrid struct{ placement, cols, rows uint32 }
	var virtual map[virtualKey]virtualGrid
	var out []ImagePlacement
	for more := true; more && len(out) < maxImagePlacements; more = e.pi.Next() {
		info, err := e.pi.Info()
		if err != nil {
			continue
		}
		if info.IsVirtual {
			if len(rows) == 0 {
				continue
			}
			if virtual == nil {
				virtual = make(map[virtualKey]virtualGrid)
			}
			g := virtualGrid{info.PlacementID, info.Columns, info.Rows}
			virtual[virtualKey{info.ImageID, info.PlacementID}] = g
			// Placement 0 is what a cell that names none asks for: any will do.
			// The lowest, because the iterator's order changes as the engine's
			// table does, and the picture would jump about with it.
			anyKey := virtualKey{image: info.ImageID}
			if have, ok := virtual[anyKey]; !ok || g.placement < have.placement {
				virtual[anyKey] = g
			}
			continue
		}
		img := kg.Image(info.ImageID)
		if img == nil {
			continue
		}
		ri, err := e.pi.RenderInfo(img, e.term)
		if err != nil || !ri.ViewportVisible || ri.PixelWidth == 0 || ri.PixelHeight == 0 ||
			ri.SourceWidth == 0 || ri.SourceHeight == 0 {
			continue
		}
		m := meta(info.ImageID) // last, since the first time it reads every pixel
		if m == nil {
			continue
		}
		cw, ch := float64(e.cellW), float64(e.cellH)
		p := ImagePlacement{
			ID: info.ImageID, Key: m.key, Z: info.Z,
			X: round(float64(ri.ViewportCol) + float64(info.XOffset)/cw),
			Y: round(float64(ri.ViewportRow) + float64(info.YOffset)/ch),
			W: round(float64(ri.PixelWidth) / cw), H: round(float64(ri.PixelHeight) / ch),
			SrcX: float64(ri.SourceX), SrcY: float64(ri.SourceY),
			SrcW: float64(ri.SourceWidth), SrcH: float64(ri.SourceHeight),
		}
		p.wholeSource(m.width, m.height)
		out = append(out, p)
	}

	if virtual != nil {
		for _, b := range stackPlaceholders(rows) {
			if len(out) >= maxImagePlacements {
				break
			}
			g, ok := virtual[virtualKey{b.imageID(), b.cell.placement}]
			if !ok {
				continue
			}
			m := meta(b.imageID())
			if m == nil {
				continue
			}
			if p, ok := b.place(m.width, m.height, g.cols, g.rows, e.cellW, e.cellH); ok {
				p.Key = m.key
				out = append(out, p)
			}
		}
	}
	e.imageMetas = seen

	// By layer, then by id, which is the protocol's order. The rest only makes the
	// order the same every time: the engine keeps placements in a hash table, and
	// a list that came out shuffled would look like a changed screen.
	slices.SortFunc(out, func(a, b ImagePlacement) int {
		return cmp.Or(cmp.Compare(a.Z, b.Z), cmp.Compare(a.ID, b.ID),
			cmp.Compare(a.Y, b.Y), cmp.Compare(a.X, b.X),
			cmp.Compare(a.W, b.W), cmp.Compare(a.H, b.H),
			cmp.Compare(a.SrcX, b.SrcX), cmp.Compare(a.SrcY, b.SrcY),
			cmp.Compare(a.SrcW, b.SrcW), cmp.Compare(a.SrcH, b.SrcH))
	})
	return out
}

// imageMeta describes an image, from the last snapshot's notes when it hasn't
// changed since, and files the answer in seen. nil when it can't be read.
func (e *ghosttyEmulator) imageMeta(img *libghostty.KittyGraphicsImage, id uint32, seen map[uint64]imageMeta) *imageMeta {
	if img == nil {
		return nil
	}
	gen, err := imageGeneration(img)
	if err != nil {
		return nil
	}
	m, ok := e.imageMetas[gen]
	if !ok {
		info, err := img.Info()
		if err != nil || len(info.Data) == 0 {
			return nil
		}
		m = imageMeta{id: id, width: info.Width, height: info.Height, key: imageKey(info)}
	}
	seen[gen] = m
	return &m
}

// imageKey names an image by what is in it.
//
// By content and not by generation, because sending the same picture again is
// common: a program redrawing its screen sends everything, and a file manager
// shows the same thumbnail each time it is selected. With a new name each time
// the page would fetch and decode it again, and show nothing until it had.
// Hashing costs a few milliseconds for a full-window picture, once per upload.
func imageKey(info *libghostty.KittyGraphicsImageInfo) string {
	var h maphash.Hash
	h.SetSeed(imageKeySeed)
	fmt.Fprintf(&h, "%dx%d %d;", info.Width, info.Height, info.Format)
	h.Write(info.Data)
	return fmt.Sprintf("%016x", h.Sum64())
}

func imageGeneration(img *libghostty.KittyGraphicsImage) (gen uint64, err error) {
	err = img.GetMulti([]libghostty.KittyGraphicsImageData{imageDataGeneration},
		[]unsafe.Pointer{unsafe.Pointer(&gen)})
	return gen, err
}

// Image copies out the pixels behind a key from the last snapshot. The copy is
// what lets the caller let go of the terminal before doing anything slow with
// them.
func (e *ghosttyEmulator) Image(key string) (*Image, bool) {
	kg, err := e.term.KittyGraphics()
	if err != nil {
		return nil, false
	}
	for gen, m := range e.imageMetas {
		if m.key != key {
			continue
		}
		// The terminal has moved on since the snapshot, and the id may be
		// another picture by now, or one on the other screen.
		img := kg.Image(m.id)
		if img == nil {
			continue
		}
		if now, err := imageGeneration(img); err != nil || now != gen {
			continue
		}
		info, err := img.Info()
		if err != nil {
			continue
		}
		out := &Image{Width: int(info.Width), Height: int(info.Height), Pix: bytes.Clone(info.Data)}
		switch info.Format {
		case libghostty.KittyImageFormatRGB:
			out.Format = ImageRGB
		case libghostty.KittyImageFormatRGBA:
			out.Format = ImageRGBA
		case libghostty.KittyImageFormatGray:
			out.Format = ImageGray
		case libghostty.KittyImageFormatGrayAlpha:
			out.Format = ImageGrayAlpha
		default:
			continue // a stored image is always one of these
		}
		return out, true
	}
	return nil, false
}

// placeholder reads the current render cell as an image placeholder, if it is
// one. text is the cell's text, which the caller already has; the colours need
// the full style, a second read that only these cells pay for (see underline).
func (e *ghosttyEmulator) placeholder(text string) (placeholderCell, bool) {
	if len(text) < len(placeholderPrefix) || text[:len(placeholderPrefix)] != placeholderPrefix {
		return placeholderCell{}, false
	}
	st, err := e.rc.Style()
	if err != nil {
		return placeholderCell{}, false
	}
	return parsePlaceholder(text, colorNumber(st.FgColor()), colorNumber(st.UnderlineColor()))
}

// colorNumber is the id a placeholder's colour spells: an RGB colour's 24 bits,
// or a palette index as it is.
func colorNumber(c libghostty.StyleColor) uint32 {
	switch c.Tag {
	case libghostty.StyleColorPalette:
		return uint32(c.Palette)
	case libghostty.StyleColorRGB:
		return uint32(c.RGB.R)<<16 | uint32(c.RGB.G)<<8 | uint32(c.RGB.B)
	default:
		return 0
	}
}
