// Command winres draws CoView's icon (the page's brand mark on a dark tile)
// and writes it as the Windows icon resource rsrc_windows_amd64.syso, which
// go build links into CoView.exe. MyGo's windows load icon 1 for their title
// bar and taskbar button. The .syso also carries the application manifest
// `mygo build` would write: without one, Windows treats an exe whose PE header
// says 6.1 (what go build writes when it links with an older external linker,
// as cgo builds do) as a Windows 7 program and refuses the layered child
// window MyGo draws the window controls in.
//
//	cd coview && go generate     (or: go run ./winres [preview.png])
package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
)

// Drawn per size rather than scaled down, so 16 and 24 px stay crisp.
var sizes = []int{16, 20, 24, 32, 40, 48, 64, 128, 256}

func main() {
	var images [][]byte
	for _, s := range sizes {
		var b bytes.Buffer
		if err := png.Encode(&b, draw(s)); err != nil {
			log.Fatal(err)
		}
		images = append(images, b.Bytes())
	}
	if err := os.WriteFile("rsrc_windows_amd64.syso", syso(images), 0o644); err != nil {
		log.Fatal(err)
	}
	if len(os.Args) > 1 { // a large preview to look at
		f, err := os.Create(os.Args[1])
		if err != nil {
			log.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, draw(512)); err != nil {
			log.Fatal(err)
		}
	}
}

type rgba struct{ r, g, b, a float64 } // premultiplied, 0..1

func over(dst, src rgba) rgba {
	k := 1 - src.a
	return rgba{src.r + dst.r*k, src.g + dst.g*k, src.b + dst.b*k, src.a + dst.a*k}
}

func solid(hex uint32, a float64) rgba {
	return rgba{float64(hex>>16&255) / 255 * a, float64(hex>>8&255) / 255 * a, float64(hex&255) / 255 * a, a}
}

// shade is the icon at a point of its 256 x 256 design.
func shade(x, y float64) rgba {
	var c rgba
	// The tile: a rounded square with a soft top-to-bottom gradient and a faint rim
	const lo, hi, r = 16.0, 240.0, 56.0
	qx, qy := math.Max(math.Abs(x-128)-(hi-lo)/2+r, 0), math.Max(math.Abs(y-128)-(hi-lo)/2+r, 0)
	edge := math.Hypot(qx, qy) - r // < 0 inside
	if edge > 0 {
		return c
	}
	t := (y - lo) / (hi - lo)
	top, bottom := solid(0x2a2d36, 1), solid(0x0e0f13, 1)
	c = rgba{top.r + (bottom.r-top.r)*t, top.g + (bottom.g-top.g)*t, top.b + (bottom.b-top.b)*t, 1}
	if edge > -4 {
		c = over(c, solid(0xffffff, .07))
	}
	// The mark: two overlapping circles, as in the page's header
	if math.Hypot(x-104, y-128) < 52 {
		c = over(c, solid(0xececef, 1))
	}
	if math.Hypot(x-152, y-128) < 52 {
		c = over(c, solid(0x5b8cff, .9))
	}
	return c
}

func draw(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	const ss = 8 // samples per pixel side
	unit := 256 / float64(size)
	for py := range size {
		for px := range size {
			var sum rgba
			for sy := range ss {
				for sx := range ss {
					c := shade((float64(px)+(float64(sx)+.5)/ss)*unit, (float64(py)+(float64(sy)+.5)/ss)*unit)
					sum = rgba{sum.r + c.r, sum.g + c.g, sum.b + c.b, sum.a + c.a}
				}
			}
			n := float64(ss * ss)
			if a := sum.a / n; a > 0 {
				img.SetNRGBA(px, py, color.NRGBA{uint8(sum.r/sum.a*255 + .5), uint8(sum.g/sum.a*255 + .5), uint8(sum.b/sum.a*255 + .5), uint8(a*255 + .5)})
			}
		}
	}
	return img
}

// manifest mirrors the one `mygo build` writes (cmd/mygo/winres.go).
const manifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <dependency>
    <dependentAssembly>
      <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
    </dependentAssembly>
  </dependency>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application>
      <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
    </application>
  </compatibility>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2</dpiAwareness>
      <activeCodePage xmlns="http://schemas.microsoft.com/SMI/2019/WindowsSettings">UTF-8</activeCodePage>
    </windowsSettings>
  </application>
</assembly>
`

// syso is a COFF object with one .rsrc section: RT_ICON images 1..n,
// RT_GROUP_ICON 1 listing them and RT_MANIFEST 1, the layout `mygo build`
// writes.
func syso(images [][]byte) []byte {
	const rtIcon, rtGroupIcon, rtManifest = 3, 14, 24
	var group bytes.Buffer
	le := binary.LittleEndian
	_ = binary.Write(&group, le, [3]uint16{0, 1, uint16(len(images))})
	for i, img := range images {
		dim := byte(sizes[i]) // 256 wraps to 0, which means 256
		group.Write([]byte{dim, dim, 0, 0})
		_ = binary.Write(&group, le, [2]uint16{1, 32})
		_ = binary.Write(&group, le, uint32(len(img)))
		_ = binary.Write(&group, le, uint16(i+1))
	}
	res := []struct {
		typ  uint32
		data [][]byte // ids 1..n
	}{{rtIcon, images}, {rtGroupIcon, [][]byte{group.Bytes()}}, {rtManifest, [][]byte{[]byte(manifest)}}}

	// Three levels of directories (type, id, language), the data entries,
	// then the data; data entries hold RVAs, which the linker fills in from relocations.
	dirSize := func(n int) int { return 16 + 8*n }
	size, count := dirSize(len(res)), 0
	for _, t := range res {
		size += dirSize(len(t.data)) + len(t.data)*dirSize(1)
		count += len(t.data)
	}
	entriesAt := size
	dataAt := entriesAt + 16*count
	raw := make([]byte, dataAt)
	dir := func(at, n int) { le.PutUint16(raw[at+14:], uint16(n)) } // NumberOfIdEntries
	var relocs []uint32
	var data bytes.Buffer
	dir(0, len(res))
	next, entry := dirSize(len(res)), entriesAt
	for i, t := range res {
		le.PutUint32(raw[16+8*i:], t.typ)
		le.PutUint32(raw[16+8*i+4:], uint32(next)|0x80000000)
		idDir := next
		dir(idDir, len(t.data))
		next += dirSize(len(t.data))
		for j, d := range t.data {
			le.PutUint32(raw[idDir+16+8*j:], uint32(j+1))
			le.PutUint32(raw[idDir+16+8*j+4:], uint32(next)|0x80000000)
			dir(next, 1)
			le.PutUint32(raw[next+16:], 0x0409) // en-US; Windows falls back to it for any language
			le.PutUint32(raw[next+20:], uint32(entry))
			next += dirSize(1)
			for data.Len()%8 != 0 {
				data.WriteByte(0)
			}
			le.PutUint32(raw[entry:], uint32(dataAt+data.Len()))
			le.PutUint32(raw[entry+4:], uint32(len(d)))
			relocs = append(relocs, uint32(entry))
			entry += 16
			data.Write(d)
		}
	}
	raw = append(raw, data.Bytes()...)
	for len(raw)%4 != 0 {
		raw = append(raw, 0)
	}

	var out bytes.Buffer
	const headerSize, sectionHeaderSize = 20, 40
	rawAt := headerSize + sectionHeaderSize
	relocAt := rawAt + len(raw)
	symbolsAt := relocAt + 10*len(relocs)
	_ = binary.Write(&out, le, struct {
		Machine, Sections                   uint16
		Time, Symbols, SymbolCount          uint32
		OptionalHeaderSize, Characteristics uint16
	}{0x8664, 1, 0, uint32(symbolsAt), 1, 0, 0}) // AMD64
	_ = binary.Write(&out, le, struct {
		Name                                        [8]byte
		VirtualSize, VirtualAddress, RawSize, RawAt uint32
		RelocAt, LineNumbersAt                      uint32
		Relocs, LineNumbers                         uint16
		Characteristics                             uint32
	}{[8]byte{'.', 'r', 's', 'r', 'c'}, 0, 0, uint32(len(raw)), uint32(rawAt), uint32(relocAt), 0, uint16(len(relocs)), 0, 0x40000040})
	out.Write(raw)
	for _, r := range relocs {
		_ = binary.Write(&out, le, r)         // VirtualAddress
		_ = binary.Write(&out, le, uint32(0)) // symbol 0: the section
		_ = binary.Write(&out, le, uint16(3)) // IMAGE_REL_AMD64_ADDR32NB
	}
	// The section symbol, then an empty string table
	out.Write([]byte{'.', 'r', 's', 'r', 'c', 0, 0, 0})
	_ = binary.Write(&out, le, uint32(0)) // Value
	_ = binary.Write(&out, le, uint16(1)) // SectionNumber
	_ = binary.Write(&out, le, uint16(0)) // Type
	out.Write([]byte{3, 0})               // IMAGE_SYM_CLASS_STATIC, no aux symbols
	_ = binary.Write(&out, le, uint32(4))
	return out.Bytes()
}
