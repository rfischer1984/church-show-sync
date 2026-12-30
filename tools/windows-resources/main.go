// Command windows-resources makes cmd/church-show-sync/rsrc_windows_amd64.syso, which Go puts in the
// Windows program by itself: the admin page's logo as its icon, and its manifest. Run it from the
// repository's root when one of those changes:
//
//	go run ./tools/windows-resources
//
// It leaves out a version, because Windows's installer keeps a file whose version stayed the same.
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
)

const (
	folder = "cmd/church-show-sync"
	logo   = "web/admin/assets/logo.png"

	typeIcon      = 3
	typeIconGroup = 14
	typeManifest  = 24
	english       = 0x409
)

var iconSizes = []int{16, 20, 24, 32, 48, 64, 128}

type resource struct {
	kind, id uint32
	data     []byte
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	f, err := os.Open(logo)
	if err != nil {
		return err
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return err
	}
	manifest, err := os.ReadFile(filepath.Join(folder, "church-show-sync.manifest"))
	if err != nil {
		return err
	}
	// Sorted by kind and then id, as Windows looks them up.
	var all []resource
	group := le(uint16(0), uint16(1), uint16(len(iconSizes)))
	for i, size := range iconSizes {
		icon := bitmap(img, size)
		all = append(all, resource{typeIcon, uint32(i + 1), icon})
		group = append(group, le(uint8(size), uint8(size), uint8(0), uint8(0), uint16(1), uint16(32), uint32(len(icon)), uint16(i+1))...)
	}
	all = append(all, resource{typeIconGroup, 1, group}, resource{typeManifest, 1, manifest})
	return os.WriteFile(filepath.Join(folder, "rsrc_windows_amd64.syso"), object(all), 0o644)
}

func le(values ...any) []byte {
	var b bytes.Buffer
	for _, v := range values {
		if err := binary.Write(&b, binary.LittleEndian, v); err != nil {
			panic(err)
		}
	}
	return b.Bytes()
}

// bitmap is the picture in one size as an icon has it: a header, the rows from the bottom up in blue,
// green, red and alpha, and an empty mask. Each dot is the average of what it covers.
func bitmap(img image.Image, size int) []byte {
	b := le(uint32(40), int32(size), int32(2*size), uint16(1), uint16(32), uint32(0), uint32(0), int32(0), int32(0), uint32(0), uint32(0))
	const parts = 8 // of a dot, each way
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	for y := size - 1; y >= 0; y-- {
		for x := range size {
			var red, green, blue, alpha uint64
			for i := range parts * parts {
				px := (x*parts + i%parts) * w / (size * parts)
				py := (y*parts + i/parts) * h / (size * parts)
				r, g, bl, a := img.At(img.Bounds().Min.X+px, img.Bounds().Min.Y+py).RGBA() // times alpha
				red, green, blue, alpha = red+uint64(r), green+uint64(g), blue+uint64(bl), alpha+uint64(a)
			}
			plain := func(c uint64) byte {
				if alpha == 0 {
					return 0
				}
				return byte(c * 255 / alpha)
			}
			b = append(b, plain(blue), plain(green), plain(red), byte(alpha/(parts*parts)>>8))
		}
	}
	return append(b, make([]byte, (size+31)/32*4*size)...)
}

// object is an object file with one section, .rsrc: folders by kind, id and language, then where each
// thing is, then the things. The linker adds the section's place to those, so each has a relocation.
func object(all []resource) []byte {
	var kinds []uint32
	count := map[uint32]int{}
	for _, r := range all {
		if count[r.kind] == 0 {
			kinds = append(kinds, r.kind)
		}
		count[r.kind]++
	}
	const head, entry, below = 16, 8, uint32(1) << 31 // below: the entry is another folder
	table := func(entries int) []byte { return le(uint32(0), uint32(0), uint32(0), uint16(0), uint16(entries)) }
	idsAt := head + entry*len(kinds)
	langsAt := idsAt + head*len(kinds) + entry*len(all)
	placesAt := langsAt + (head+entry)*len(all)
	dataAt := placesAt + 16*len(all)

	top, ids, langs, places := table(len(kinds)), []byte{}, []byte{}, []byte{}
	var data, relocations []byte
	n := 0
	for _, kind := range kinds {
		top = append(top, le(kind, below|uint32(idsAt+len(ids)))...)
		ids = append(ids, table(count[kind])...)
		for ; n < len(all) && all[n].kind == kind; n++ {
			ids = append(ids, le(all[n].id, below|uint32(langsAt+len(langs)))...)
			langs = append(langs, table(1)...)
			langs = append(langs, le(uint32(english), uint32(placesAt+len(places)))...)
			const relative = 3 // IMAGE_REL_AMD64_ADDR32NB
			relocations = append(relocations, le(uint32(placesAt+len(places)), uint32(0), uint16(relative))...)
			places = append(places, le(uint32(dataAt+len(data)), uint32(len(all[n].data)), uint32(0), uint32(0))...)
			data = append(data, all[n].data...)
			data = append(data, make([]byte, -len(data)&7)...)
		}
	}
	section := bytes.Join([][]byte{top, ids, langs, places, data}, nil)

	const fileHead, sectionHead = 20, 40
	at := uint32(fileHead + sectionHead)
	relocationsAt := at + uint32(len(section))
	symbolsAt := relocationsAt + uint32(len(relocations))
	name := [8]byte{'.', 'r', 's', 'r', 'c'}
	return bytes.Join([][]byte{
		le(uint16(0x8664), uint16(1), uint32(0), symbolsAt, uint32(1), uint16(0), uint16(0)),
		le(name, uint32(0), uint32(0), uint32(len(section)), at, relocationsAt, uint32(0), uint16(len(all)), uint16(0), uint32(0x40000040)),
		section,
		relocations,
		le(name, uint32(0), int16(1), uint16(0), uint8(3), uint8(0)),
		le(uint32(4)),
	}, nil)
}
