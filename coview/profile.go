package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif" // avatars may come from any of these; a GIF gives its first frame
	"image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// A profile is who a member is to the room: a name, a one-line bio and an avatar. The avatar is
// a small square JPEG, sent once on joining; the member list carries only its hash.
type Profile struct {
	Name   string
	Bio    string
	Avatar []byte // avatarSide² JPEG; nil shows the name's initial
}

const (
	maxNameLen = 24 // characters, as the lobby's field allows
	maxBioLen  = 40

	avatarSide     = 160      // 80 DIPs at 200% scaling, the largest it shows
	maxAvatarBytes = 32 << 10 // fits a /join request (64 KB) as base64, with the cert
	maxAvatarFile  = 10 << 20 // the picture picked, before it is made small
	maxAvatarPx    = 8000     // a side; checked before decoding, so a huge picture can't eat the memory
	minAvatarPx    = 64       // a side; smaller ones blur once enlarged
	maxSentSide    = 256      // what the owner accepts from a member, a side
)

// cleanText makes typed text fit for the room: one line, no control characters, trimmed, at most
// limit characters.
func cleanText(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case unicode.IsControl(r) || r == unicode.ReplacementChar:
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > limit {
		s = strings.TrimSpace(string(r[:limit]))
	}
	return s
}

func cleanName(s string) string { return cleanText(s, maxNameLen) }
func cleanBio(s string) string  { return cleanText(s, maxBioLen) }

// avatarHash names an avatar by its bytes: 16 hex digits of their SHA-256, "" for none.
func avatarHash(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

// readPicture reads a picture file the user picked, refusing what is too big to be one.
func readPicture(path string) ([]byte, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("打不开这个文件：%w", err)
	}
	if st.IsDir() {
		return nil, errors.New("请选择一张图片，而不是文件夹")
	}
	if st.Size() > maxAvatarFile {
		return nil, errors.New("图片超过 10 MB 了，换一张小一点的")
	}
	return os.ReadFile(path)
}

// pictureSize checks a picture the user picked can be an avatar, and returns its size as it
// shows: upright, as its camera's EXIF orientation says, as the window shows it.
func pictureSize(data []byte) (w, h int, err error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0, errors.New("CoView 认不出这张图片，请选 PNG、JPEG、GIF 或 WebP")
	}
	if cfg.Width > maxAvatarPx || cfg.Height > maxAvatarPx {
		return 0, 0, fmt.Errorf("图片太大了（%d×%d），边长不能超过 %d", cfg.Width, cfg.Height, maxAvatarPx)
	}
	if cfg.Width < minAvatarPx || cfg.Height < minAvatarPx {
		return 0, 0, fmt.Errorf("图片太小了（%d×%d），至少要 %d×%d", cfg.Width, cfg.Height, minAvatarPx, minAvatarPx)
	}
	if exifOrientation(data) >= 5 {
		return cfg.Height, cfg.Width, nil
	}
	return cfg.Width, cfg.Height, nil
}

// centerSquare is the largest square in the middle of a w×h picture, the avatar picked by default.
func centerSquare(w, h int) image.Rectangle {
	side := min(w, h)
	x, y := (w-side)/2, (h-side)/2
	return image.Rect(x, y, x+side, y+side)
}

// makeAvatar makes a picture an avatar: the square crop of it, in the picture's upright pixels
// (centerSquare when empty), avatarSide pixels a side, transparent parts on white, as a JPEG of
// at most maxAvatarBytes. A crop not square or not inside the picture is made so.
func makeAvatar(data []byte, crop image.Rectangle) ([]byte, error) {
	w, h, err := pictureSize(data)
	if err != nil {
		return nil, err
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("这张图片读不出来，可能已经损坏")
	}
	if crop.Empty() {
		crop = centerSquare(w, h)
	}
	side := max(1, min(crop.Dx(), crop.Dy(), w, h))
	x, y := min(max(crop.Min.X, 0), w-side), min(max(crop.Min.Y, 0), h-side)

	// The crop in the pixels as stored, which a camera may have stored turned.
	o := exifOrientation(data)
	ax, ay := uprightToStored(o, x, y, w, h)
	bx, by := uprightToStored(o, x+side-1, y+side-1, w, h)
	b := src.Bounds()
	from := image.Rect(min(ax, bx), min(ay, by), max(ax, bx)+1, max(ay, by)+1).Add(b.Min)

	dst := image.NewRGBA(image.Rect(0, 0, avatarSide, avatarSide))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, from, xdraw.Over, nil)
	if o > 1 {
		dst = turnUpright(dst, o)
	}
	for _, q := range []int{85, 75, 65, 50} {
		var out bytes.Buffer
		if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: q}); err != nil {
			return nil, err
		}
		if out.Len() <= maxAvatarBytes {
			return out.Bytes(), nil
		}
	}
	return nil, errors.New("这张图片压缩后还是太大，换一张试试")
}

// uprightToStored maps the pixel (x, y) of a w×h picture as it shows to where the picture stores
// it, by EXIF orientation o: a photo taken holding the camera upright is stored on its side.
func uprightToStored(o, x, y, w, h int) (int, int) {
	switch o {
	case 2:
		return w - 1 - x, y
	case 3:
		return w - 1 - x, h - 1 - y
	case 4:
		return x, h - 1 - y
	case 5:
		return y, x
	case 6:
		return y, w - 1 - x
	case 7:
		return h - 1 - y, w - 1 - x
	case 8:
		return h - 1 - y, x
	}
	return x, y
}

// turnUpright turns and flips a square stored by EXIF orientation o to show upright.
func turnUpright(m *image.RGBA, o int) *image.RGBA {
	n := m.Bounds().Dx()
	out := image.NewRGBA(image.Rect(0, 0, n, n))
	for y := range n {
		for x := range n {
			sx, sy := uprightToStored(o, x, y, n, n)
			copy(out.Pix[out.PixOffset(x, y):][:4], m.Pix[m.PixOffset(sx, sy):][:4])
		}
	}
	return out
}

// exifOrientation is a JPEG's EXIF orientation, 1 to 8: 1, as it is stored, for other pictures
// and for a JPEG that doesn't say.
func exifOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return 1
	}
	for i := 2; i+4 <= len(data) && data[i] == 0xff; {
		marker := data[i+1]
		if marker == 0xd9 || marker == 0xda { // the end, or the picture's data: no EXIF before it
			break
		}
		n := int(data[i+2])<<8 | int(data[i+3])
		if n < 2 || i+2+n > len(data) {
			break
		}
		if seg := data[i+4 : i+2+n]; marker == 0xe1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			return tiffOrientation(seg[6:])
		}
		i += 2 + n
	}
	return 1
}

// tiffOrientation reads the Orientation tag of the first IFD of EXIF's TIFF data.
func tiffOrientation(t []byte) int {
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	ifd := int(bo.Uint32(t[4:]))
	if ifd < 8 || ifd+2 > len(t) {
		return 1
	}
	count := int(bo.Uint16(t[ifd:]))
	for k := range count {
		e := ifd + 2 + 12*k
		if e+12 > len(t) {
			break
		}
		if bo.Uint16(t[e:]) == 0x0112 && bo.Uint16(t[e+2:]) == 3 { // Orientation, a SHORT
			if o := int(bo.Uint16(t[e+8:])); o >= 1 && o <= 8 {
				return o
			}
			return 1
		}
	}
	return 1
}

// validAvatar is the owner's check of an avatar a member sent: a small JPEG that decodes.
// Members never see what the owner refused; the member just shows their initial.
func validAvatar(b []byte) bool {
	if len(b) == 0 || len(b) > maxAvatarBytes {
		return false
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxSentSide || cfg.Height > maxSentSide {
		return false
	}
	_, err = jpeg.Decode(bytes.NewReader(b))
	return err == nil
}

// avatarFile is where this CoView keeps its own avatar.
func avatarFile(dataDir string) string { return filepath.Join(dataDir, "avatar.jpg") }

// readAvatar loads the saved avatar if it is the one the prefs name, else nil.
func readAvatar(dataDir, hash string) []byte {
	if hash == "" {
		return nil
	}
	b, err := os.ReadFile(avatarFile(dataDir))
	if err != nil || avatarHash(b) != hash {
		return nil
	}
	return b
}
