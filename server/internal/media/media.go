// Package media inspects uploads and makes image previews and avatars.
package media

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	_ "image/gif" // registers the GIF decoder
	"image/jpeg"
	"image/png"
	"mime"
	"net/http"
	"path/filepath"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// MaxPixels bounds how large an image we will decode, to cap memory use.
const MaxPixels = 50_000_000

// ThumbSize is the longest side of generated previews: sharp at 2x for a ~400px display.
const ThumbSize = 800

// Info describes an upload.
type Info struct {
	ContentType string
	// Image is true for formats browsers can safely show inline (PNG, JPEG, GIF, WebP).
	Image         bool
	Width, Height int // display size after EXIF rotation; 0 if not an image
	orientation   int
}

var inlineImages = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}

// Inspect sniffs the content type from the bytes (never trusting the client)
// and reads image dimensions without decoding the whole image.
func Inspect(data []byte, name string) Info {
	ct := http.DetectContentType(data)
	if ct == "application/octet-stream" || strings.HasPrefix(ct, "text/plain") {
		// Plain bytes: the extension is a better hint (e.g. .pdf is sniffed, .csv is not).
		if byExt := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); byExt != "" && !inlineImages[byExt] {
			ct = byExt
		}
	}
	info := Info{ContentType: ct}
	if !inlineImages[ct] {
		return info
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > MaxPixels {
		return info
	}
	info.Image = true
	info.Width, info.Height = cfg.Width, cfg.Height
	if ct == "image/jpeg" {
		info.orientation = jpegOrientation(data)
		if info.orientation >= 5 {
			info.Width, info.Height = info.Height, info.Width
		}
	}
	return info
}

// Thumbnail returns a downscaled, upright preview, or nil if the original is fine to show as is.
// GIFs are left alone so animations keep playing.
func Thumbnail(data []byte, info Info) ([]byte, string, error) {
	if !info.Image || info.ContentType == "image/gif" {
		return nil, "", nil
	}
	big := max(info.Width, info.Height) > ThumbSize || len(data) > 1<<20
	if !big && info.orientation <= 1 {
		return nil, "", nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	w, h := fit(info.Width, info.Height, ThumbSize)
	out := orient(scale(img, w, h, info.orientation), info.orientation)
	return encode(out)
}

// Avatar returns a 256x256 JPEG cropped from the centre of the image.
func Avatar(data []byte) ([]byte, error) {
	info := Inspect(data, "")
	if !info.Image {
		return nil, errNotImage
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	img = orient(img, info.orientation)
	b := img.Bounds()
	side := min(b.Dx(), b.Dy())
	crop := image.Rect(0, 0, side, side).Add(b.Min).Add(image.Pt((b.Dx()-side)/2, (b.Dy()-side)/2))
	dst := image.NewRGBA(image.Rect(0, 0, 256, 256))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, crop, draw.Over, nil)
	var buf bytes.Buffer
	err = jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 85})
	return buf.Bytes(), err
}

type mediaError string

func (e mediaError) Error() string { return string(e) }

const errNotImage = mediaError("not a supported image")

// fit scales w x h down so the longest side is at most size.
func fit(w, h, size int) (int, int) {
	if w <= size && h <= size {
		return w, h
	}
	if w >= h {
		return size, max(1, h*size/w)
	}
	return max(1, w*size/h), size
}

// scale resizes img so that, after applying orientation, it is w x h.
func scale(img image.Image, w, h, orientation int) image.Image {
	if orientation >= 5 {
		w, h = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.BiLinear.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)
	return dst
}

// orient applies an EXIF orientation (1-8) so the image is upright.
func orient(img image.Image, o int) image.Image {
	if o <= 1 || o > 8 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	ow, oh := w, h
	if o >= 5 {
		ow, oh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, ow, oh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch o {
			case 2:
				dx, dy = w-1-x, y
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dx, dy = x, h-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			dst.Set(dx, dy, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}

// encode writes JPEG for opaque images and PNG when transparency must be kept.
func encode(img image.Image) ([]byte, string, error) {
	var buf bytes.Buffer
	if o, ok := img.(interface{ Opaque() bool }); ok && !o.Opaque() {
		err := png.Encode(&buf, img)
		return buf.Bytes(), "image/png", err
	}
	err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 82})
	return buf.Bytes(), "image/jpeg", err
}

// jpegOrientation reads the EXIF orientation tag (1 if absent).
func jpegOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	i := 2
	for i+4 <= len(data) {
		if data[i] != 0xFF {
			return 1
		}
		marker := data[i+1]
		if marker == 0xDA || marker == 0xD9 { // start of scan / end of image
			return 1
		}
		n := int(binary.BigEndian.Uint16(data[i+2:]))
		seg := data[i+4 : min(len(data), i+2+n)]
		if marker == 0xE1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			return tiffOrientation(seg[6:])
		}
		i += 2 + n
	}
	return 1
}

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
	if ifd+2 > len(t) {
		return 1
	}
	count := int(bo.Uint16(t[ifd:]))
	for e := 0; e < count; e++ {
		p := ifd + 2 + e*12
		if p+12 > len(t) {
			return 1
		}
		if bo.Uint16(t[p:]) == 0x0112 {
			if o := int(bo.Uint16(t[p+8:])); o >= 1 && o <= 8 {
				return o
			}
			return 1
		}
	}
	return 1
}
