// Image decoding for the editor's image viewer: the standard library's
// PNG/JPEG/GIF decoders plus a hand-rolled BMP decoder (the repo stays
// dependency-free; golang.org/x/image is not a dependency).

package editor

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	// The stdlib decoders register themselves on image.Decode.
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"strings"
)

// imageExts are the extensions the viewer claims (checked after decoding
// succeeds, so a .png-named text file still opens as text... no — the
// name gates the attempt; decode failure falls back to text/binary
// classification).
var imageExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".bmp": true,
	".apng": true, ".jfif": true, ".pjpeg": true, ".pjp": true,
}

// IsImageName reports whether a file name looks like a supported image.
func IsImageName(name string) bool {
	i := strings.LastIndexByte(name, '.')
	if i < 0 {
		return false
	}
	return imageExts[strings.ToLower(name[i:])]
}

// maxImagePixels bounds decoded storage independently of compressed file size.
// A small PNG can otherwise expand to several gigabytes before display.
const maxImagePixels = 32 << 20

func checkImageSize(w, h int) error {
	if w <= 0 || h <= 0 || int64(w)*int64(h) > maxImagePixels {
		return fmt.Errorf("image: dimensions %dx%d exceed the %d pixel limit", w, h, maxImagePixels)
	}
	return nil
}

// DecodeImage decodes PNG/JPEG/GIF/BMP bytes (BMP by the hand-rolled
// decoder below; everything else through image.Decode).
func DecodeImage(data []byte) (image.Image, error) {
	if len(data) < 8 {
		return nil, errors.New("image: too short")
	}
	// BMP magic "BM" — the stdlib has no BMP decoder.
	if data[0] == 'B' && data[1] == 'M' {
		return decodeBMP(data)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if err := checkImageSize(cfg.Width, cfg.Height); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	return normalizeImage(img), nil
}

// normalizeImage converts palette-backed decodes (GIF's *image.Paletted,
// PNG's palette variants) into *image.NRGBA. The renderer's atlas keys an
// image off its backing pixel-buffer identity and only knows the standard
// storage types — a Paletted image would re-rasterize and re-upload a
// fresh tile EVERY painted frame.
func normalizeImage(img image.Image) image.Image {
	switch img.(type) {
	case *image.RGBA, *image.NRGBA, *image.Gray, *image.YCbCr, *image.Uniform:
		return img
	}
	b := img.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
	return dst
}

// subImager is the SubImage capability the stdlib image types share (the
// standard library does not export a common interface for it). The viewer
// tiles the image through SubImage so every atlas chunk fits a page.
type subImager interface {
	SubImage(r image.Rectangle) image.Image
}

// decodeBMP decodes the common BMP variants: uncompressed 1/4/8-bit
// palette, 16/24/32-bit RGB(A), bottom-up and top-down rows, OS/2 and
// Windows headers. RLE and BITFIELDS masks are rejected.
func decodeBMP(data []byte) (image.Image, error) {
	if len(data) < 14+40 {
		return nil, errors.New("bmp: truncated")
	}
	off := uint32(readLE32(data, 10)) // pixel array offset

	// DIB header: size distinguishes BITMAPCOREHEADER (12) from the
	// Windows BITMAPINFOHEADER+ family (>= 40).
	hdrSize := uint32(readLE32(data, 14))
	if hdrSize != 12 && (hdrSize < 40 || uint64(hdrSize)+14 > uint64(len(data))) {
		return nil, errors.New("bmp: invalid DIB header")
	}
	var w, h int32
	var bpp uint16
	var paletteOff int
	var paletteCount int
	var topDown bool
	if hdrSize == 12 {
		w, h = int32(int16(readLE16(data, 18))), int32(int16(readLE16(data, 20)))
		bpp = uint16(readLE16(data, 24))
		paletteOff = 14 + 12
		paletteCount = 1 << bpp
	} else {
		w = int32(readLE32(data, 18))
		h = int32(readLE32(data, 22))
		if h < 0 {
			h = -h
			topDown = true
		}
		bpp = uint16(readLE16(data, 28))
		compression := uint32(readLE32(data, 30))
		if compression != 0 {
			return nil, fmt.Errorf("bmp: compressed (method %d) not supported", compression)
		}
		paletteOff = 14 + int(hdrSize)
		if uint32(readLE32(data, 46)) > 0 {
			paletteCount = int(readLE32(data, 46))
		} else {
			paletteCount = 1 << bpp
		}
	}
	if w <= 0 || h <= 0 || w > 1<<17 || h > 1<<17 {
		return nil, errors.New("bmp: bad dimensions")
	}
	if err := checkImageSize(int(w), int(h)); err != nil {
		return nil, err
	}
	if bpp <= 8 && (paletteCount <= 0 || paletteCount > 1<<bpp) {
		return nil, errors.New("bmp: invalid palette size")
	}
	switch bpp {
	case 1, 4, 8, 24, 32:
	default:
		return nil, fmt.Errorf("bmp: %d bpp not supported", bpp)
	}

	// Uncompressed rows are 4-byte aligned. biSizeImage is the total pixel
	// array size, not a row stride (many encoders set it to zero).
	stride := (int(w)*int(bpp) + 31) / 32 * 4
	if int64(off)+int64(stride)*int64(h) > int64(len(data)) {
		return nil, errors.New("bmp: truncated pixel data")
	}

	// Palette (1/4/8-bit): BGRA quads.
	var pal []color.RGBA
	if bpp <= 8 {
		pal = make([]color.RGBA, paletteCount)
		for i := 0; i < paletteCount; i++ {
			o := paletteOff + i*4
			if o+3 >= len(data) {
				return nil, errors.New("bmp: truncated palette")
			}
			pal[i] = color.RGBA{R: data[o+2], G: data[o+1], B: data[o], A: 0xFF}
		}
	}

	img := image.NewRGBA(image.Rect(0, 0, int(w), int(h)))
	pix := data[off:]
	for y := 0; y < int(h); y++ {
		srcRow := y
		if !topDown {
			srcRow = int(h) - 1 - y
		}
		dst := img.Pix[y*img.Stride : y*img.Stride+int(w)*4]
		for x := 0; x < int(w); x++ {
			var r, g, bl, a uint8
			switch bpp {
			case 1:
				if len(pal) < 2 {
					return nil, errors.New("bmp: missing palette")
				}
				if (pix[srcRow*stride+x/8]>>(7-uint(x%8)))&1 == 1 {
					r, g, bl, a = pal[1].R, pal[1].G, pal[1].B, 0xFF
				} else {
					r, g, bl, a = pal[0].R, pal[0].G, pal[0].B, 0xFF
				}
			case 4:
				idx := (pix[srcRow*stride+x/2] >> (4 - 4*uint(x%2))) & 0xF
				if int(idx) >= len(pal) {
					return nil, errors.New("bmp: palette index out of range")
				}
				r, g, bl, a = pal[idx].R, pal[idx].G, pal[idx].B, 0xFF
			case 8:
				idx := pix[srcRow*stride+x]
				if int(idx) >= len(pal) {
					return nil, errors.New("bmp: palette index out of range")
				}
				r, g, bl, a = pal[idx].R, pal[idx].G, pal[idx].B, 0xFF
			case 24:
				o := srcRow*stride + x*3
				r, g, bl, a = pix[o+2], pix[o+1], pix[o], 0xFF
			case 32:
				o := srcRow*stride + x*4
				r, g, bl, a = pix[o+2], pix[o+1], pix[o], pix[o+3]
				if a == 0 {
					a = 0xFF
				}
			}
			d := dst[x*4:]
			d[0], d[1], d[2], d[3] = r, g, bl, a
		}
	}
	return img, nil
}

// ImageInfo returns image info ("WxH" display) for the status bar.
func ImageInfo(b *Buffer) string {
	if b.Image == nil {
		return ""
	}
	rect := b.Image.Bounds()
	return fmt.Sprintf("%d x %d px", rect.Dx(), rect.Dy())
}

// imageTileSource returns the image the viewer uploads at the given mip
// factor: the decoded source at k=1, else a cached downscaled copy (built
// once per k — the paint closure runs every frame and the atlas keys off
// the pixel buffer identity, so a fresh copy per frame would re-upload
// tiles forever).
func (b *Buffer) imageTileSource(k int) image.Image {
	if b.Image == nil || k <= 1 {
		return b.Image
	}
	if b.ImageLo != nil && b.ImageLoK == k {
		return b.ImageLo
	}
	lo := downscaleImage(b.Image, k)
	b.ImageLo, b.ImageLoK = lo, k
	return lo
}

// downscaleImage box-filters an image by an integer factor k (each output
// pixel averages the k×k source block). The result is *image.NRGBA — a
// standard-library type whose pixel buffer identity the atlas can key on
// (palette-backed decoders like GIF land here too, which otherwise re-
// upload a fresh tile every frame).
func downscaleImage(src image.Image, k int) image.Image {
	b := src.Bounds()
	w, h := (b.Dx()+k-1)/k, (b.Dy()+k-1)/k
	if w <= 0 || h <= 0 {
		return src
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var r, g, bl, a, n uint64
			y1 := min((y+1)*k, b.Dy())
			x1 := min((x+1)*k, b.Dx())
			for yy := y * k; yy < y1; yy++ {
				for xx := x * k; xx < x1; xx++ {
					sr, sg, sb, sa := src.At(b.Min.X+xx, b.Min.Y+yy).RGBA()
					r += uint64(sr)
					g += uint64(sg)
					bl += uint64(sb)
					a += uint64(sa)
					n++
				}
			}
			i := dst.PixOffset(x, y)
			dst.Pix[i] = uint8(r / n >> 8)
			dst.Pix[i+1] = uint8(g / n >> 8)
			dst.Pix[i+2] = uint8(bl / n >> 8)
			dst.Pix[i+3] = uint8(a / n >> 8)
		}
	}
	return dst
}

func readLE16(b []byte, off int) uint16 { return uint16(b[off]) | uint16(b[off+1])<<8 }

func readLE32(b []byte, off int) uint32 {
	return uint32(b[off]) | uint32(b[off+1])<<8 | uint32(b[off+2])<<16 | uint32(b[off+3])<<24
}
