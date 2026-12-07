package main

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanText(t *testing.T) {
	for _, c := range []struct{ in, name, bio string }{
		{"  小明  ", "小明", "小明"},
		{"一行\n两行\t三", "一行 两行 三", "一行 两行 三"},
		{"a\x00b​c", "ab​c", "ab​c"}, // control characters go; a zero-width space is text
		{strings.Repeat("长", 50), strings.Repeat("长", maxNameLen), strings.Repeat("长", maxBioLen)},
		{"\n \n", "", ""},
	} {
		if got := cleanName(c.in); got != c.name {
			t.Errorf("cleanName(%q) = %q, want %q", c.in, got, c.name)
		}
		if got := cleanBio(c.in); got != c.bio {
			t.Errorf("cleanBio(%q) = %q, want %q", c.in, got, c.bio)
		}
	}
}

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestMakeAvatar(t *testing.T) {
	// 600×400, its left half see-through and its right half blue: the middle square is half each
	img := image.NewNRGBA(image.Rect(0, 0, 600, 400))
	for y := range 400 {
		for x := 300; x < 600; x++ {
			img.Set(x, y, color.NRGBA{0, 0, 255, 255})
		}
	}
	data := encodePNG(t, img)
	jpg, err := makeAvatar(data, image.Rectangle{})
	if err != nil {
		t.Fatal(err)
	}
	if len(jpg) > maxAvatarBytes || !validAvatar(jpg) {
		t.Fatalf("avatar of %d bytes, valid %v", len(jpg), validAvatar(jpg))
	}
	out, err := jpeg.Decode(bytes.NewReader(jpg))
	if err != nil || out.Bounds().Dx() != avatarSide || out.Bounds().Dy() != avatarSide {
		t.Fatalf("decoded %v, %v", out.Bounds(), err)
	}
	if r, g, b, _ := out.At(20, 80).RGBA(); r>>8 < 240 || g>>8 < 240 || b>>8 < 240 {
		t.Errorf("see-through part is %d,%d,%d, want white", r>>8, g>>8, b>>8)
	}
	if r, _, b, _ := out.At(140, 80).RGBA(); r>>8 > 30 || b>>8 < 220 {
		t.Errorf("blue part is r%d b%d", r>>8, b>>8)
	}

	// A crop picks the part; one not square, or past the picture's edge, is made square inside it.
	for _, c := range []struct {
		crop        image.Rectangle
		white, blue int // an x in the avatar that is white, and one that is blue; -1 for none
	}{
		{image.Rect(0, 0, 400, 400), 20, 140},
		{image.Rect(300, 0, 600, 400), -1, 20},  // 300×300 at the top right
		{image.Rect(500, 50, 900, 450), 10, 60}, // moved back to 200,0–600,400: a quarter white
	} {
		jpg, err := makeAvatar(data, c.crop)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := jpeg.Decode(bytes.NewReader(jpg))
		if c.white >= 0 {
			if r, g, b, _ := out.At(c.white, 80).RGBA(); r>>8 < 240 || g>>8 < 240 || b>>8 < 240 {
				t.Errorf("crop %v: x %d is %d,%d,%d, want white", c.crop, c.white, r>>8, g>>8, b>>8)
			}
		}
		if c.blue >= 0 {
			if r, _, b, _ := out.At(c.blue, 80).RGBA(); r>>8 > 30 || b>>8 < 220 {
				t.Errorf("crop %v: x %d is r%d b%d, want blue", c.crop, c.blue, r>>8, b>>8)
			}
		}
	}

	for name, data := range map[string][]byte{
		"not a picture": []byte("hello"),
		"too small":     encodePNG(t, image.NewGray(image.Rect(0, 0, 32, 32))),
		"too large":     encodePNG(t, image.NewGray(image.Rect(0, 0, maxAvatarPx+1, minAvatarPx))),
	} {
		if _, err := makeAvatar(data, image.Rectangle{}); err == nil {
			t.Errorf("%s: made an avatar", name)
		}
	}
}

// withOrientation is a JPEG of img that says, in its EXIF, to show it turned by orientation o.
func withOrientation(t *testing.T, img image.Image, o byte) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	tiff := []byte("MM\x00\x2a\x00\x00\x00\x08" + // big-endian, IFD0 at 8
		"\x00\x01" + "\x01\x12\x00\x03\x00\x00\x00\x01\x00" + string([]byte{o}) + "\x00\x00" + "\x00\x00\x00\x00")
	seg := append([]byte("Exif\x00\x00"), tiff...)
	app1 := append([]byte{0xff, 0xe1, byte((len(seg) + 2) >> 8), byte(len(seg) + 2)}, seg...)
	jpg := b.Bytes()
	return append(append(append([]byte{}, jpg[:2]...), app1...), jpg[2:]...)
}

// A phone stores a photo taken upright on its side, saying in its EXIF how to turn it: the
// avatar is cut from the photo as it shows, as the window shows it.
func TestAvatarOrientation(t *testing.T) {
	// Stored 100×200: red on top, blue below.
	img := image.NewRGBA(image.Rect(0, 0, 100, 200))
	for y := range 200 {
		for x := range 100 {
			c := color.RGBA{255, 0, 0, 255}
			if y >= 100 {
				c = color.RGBA{0, 0, 255, 255}
			}
			img.Set(x, y, c)
		}
	}
	for _, c := range []struct {
		o          byte
		w, h       int
		right      string // the color of the right half, as it shows
		topOfRight string
	}{
		{1, 100, 200, "red", "red"},   // as stored: the crop at the right is past the edge, so moved in
		{3, 100, 200, "blue", "blue"}, // upside down
		{6, 200, 100, "red", "red"},   // turned a quarter right: the top goes right
		{8, 200, 100, "blue", "blue"}, // turned a quarter left: the top goes left
	} {
		data := withOrientation(t, img, c.o)
		if o := exifOrientation(data); o != int(c.o) {
			t.Fatalf("orientation %d read as %d", c.o, o)
		}
		w, h, err := pictureSize(data)
		if err != nil || w != c.w || h != c.h {
			t.Fatalf("orientation %d: %d×%d, %v, want %d×%d", c.o, w, h, err, c.w, c.h)
		}
		jpg, err := makeAvatar(data, image.Rect(100, 0, 200, 100))
		if err != nil {
			t.Fatal(err)
		}
		out, _ := jpeg.Decode(bytes.NewReader(jpg))
		r, _, b, _ := out.At(80, 20).RGBA()
		got := "red"
		if b > r {
			got = "blue"
		}
		if got != c.right {
			t.Errorf("orientation %d: the right half is %s, want %s", c.o, got, c.right)
		}
	}
	if exifOrientation(encodePNG(t, img)) != 1 || exifOrientation([]byte{0xff, 0xd8, 0xff, 0xe1, 0xff}) != 1 {
		t.Error("an orientation for a PNG or a cut JPEG")
	}
}

func TestCropView(t *testing.T) {
	v := cropView{x: 0, y: 1000, side: 100}.clamp(600, 400)
	if v != (cropView{50, 350, 100}) {
		t.Errorf("clamped to %+v", v)
	}
	if r := v.rect(); r != image.Rect(0, 300, 100, 400) {
		t.Errorf("rect %v", r)
	}
	if r := (cropView{300.4, 200, 400}).clamp(600, 400).rect(); r != image.Rect(100, 0, 500, 400) {
		t.Errorf("middle rect %v", r)
	}
}

func TestValidAvatar(t *testing.T) {
	big := func(side int) []byte {
		var b bytes.Buffer
		jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, side, side)), nil)
		return b.Bytes()
	}
	if !validAvatar(big(avatarSide)) {
		t.Error("refused an avatar CoView makes")
	}
	for name, b := range map[string][]byte{
		"none":       nil,
		"png":        encodePNG(t, image.NewGray(image.Rect(0, 0, 100, 100))),
		"too wide":   big(maxSentSide + 1),
		"too heavy":  append(big(avatarSide), make([]byte, maxAvatarBytes)...),
		"cut short":  big(avatarSide)[:200],
		"not a jpeg": []byte("\xff\xd8 not really"),
	} {
		if validAvatar(b) {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestOwnAvatar sets, keeps across a restart and clears this CoView's avatar.
func TestOwnAvatar(t *testing.T) {
	dir := t.TempDir()
	c := &Controller{dataDir: dir}
	jpg, err := c.SetAvatar(encodePNG(t, image.NewGray(image.Rect(0, 0, 200, 100))), image.Rect(20, 0, 120, 100))
	if err != nil || !validAvatar(jpg) {
		t.Fatalf("SetAvatar: %v", err)
	}
	p := readPrefs(dir)
	if p.Avatar != avatarHash(jpg) || !bytes.Equal(readAvatar(dir, p.Avatar), jpg) {
		t.Fatalf("not kept: prefs %q", p.Avatar)
	}
	huge := filepath.Join(dir, "huge.png")
	os.WriteFile(huge, nil, 0o644)
	os.Truncate(huge, maxAvatarFile+1)
	if _, err := readPicture(huge); err == nil {
		t.Fatal("read a file over 10 MB")
	}
	if _, err := c.SetAvatar([]byte("not a picture"), image.Rectangle{}); err == nil || !bytes.Equal(c.OwnAvatar(), jpg) {
		t.Fatalf("not a picture: %v, avatar changed %v", err, !bytes.Equal(c.OwnAvatar(), jpg))
	}
	c.ClearAvatar()
	if p := readPrefs(dir); p.Avatar != "" || c.OwnAvatar() != nil || readAvatar(dir, avatarHash(jpg)) != nil {
		t.Fatalf("not cleared: %+v", p)
	}
}
