package editor

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenBufferClassification(t *testing.T) {
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewNRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		data []byte
		kind BufferKind
	}{
		{"empty.txt", nil, KindText},
		{"source.go", []byte("package main\n"), KindText},
		{"text.png", []byte("not an image\n"), KindText},
		{"broken.png", []byte("bad\x00image"), KindHex},
		{"blob.bin", []byte{1, 0, 2, 3}, KindHex},
		{"image.png", encoded.Bytes(), KindImage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), tc.name)
			if err := os.WriteFile(path, tc.data, 0600); err != nil {
				t.Fatal(err)
			}
			b, err := OpenBuffer(path)
			if err != nil {
				t.Fatal(err)
			}
			if b.Kind != tc.kind {
				t.Fatalf("kind=%v, want %v", b.Kind, tc.kind)
			}
			if tc.kind == KindText && b.Text() != string(tc.data) {
				t.Fatal("changed text")
			}
			if tc.kind == KindHex && (!bytes.Equal(b.Data, tc.data) || b.DataTruncated) {
				t.Fatal("changed binary")
			}
		})
	}
}

func TestOpenBufferCapsBinaryReads(t *testing.T) {
	for _, tc := range []struct {
		name      string
		size      int64
		truncated bool
	}{
		{"exact.bin", maxHexBytes, false},
		{"large.bin", 1 << 30, true},
		{"large.png", maxImageBytes + 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), tc.name)
			f, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			// Sparse files catch read-the-world regressions without storing GBs.
			if err := f.Truncate(tc.size); err != nil {
				f.Close()
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			b, err := OpenBuffer(path)
			if err != nil {
				t.Fatal(err)
			}
			if b.Kind != KindHex || len(b.Data) != maxHexBytes || b.DataTruncated != tc.truncated {
				t.Fatalf("kind=%v bytes=%d truncated=%v", b.Kind, len(b.Data), b.DataTruncated)
			}
			if cap(b.Data) > maxHexBytes*2 {
				t.Fatalf("retained unbounded backing allocation: %d", cap(b.Data))
			}
		})
	}
}

func TestDecodeImageRejectsPixelBomb(t *testing.T) {
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewNRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	data := encoded.Bytes()
	binary.BigEndian.PutUint32(data[16:20], 100000)
	binary.BigEndian.PutUint32(data[20:24], 100000)
	binary.BigEndian.PutUint32(data[29:33], crc32.ChecksumIEEE(data[12:29]))
	if _, err := DecodeImage(data); err == nil {
		t.Fatal("accepted decompression bomb")
	}
	if err := checkImageSize(8192, 4096); err != nil {
		t.Fatal("rejected supported image")
	}
	if err := checkImageSize(0, 1); err == nil {
		t.Fatal("accepted empty dimensions")
	}
}

func testBMP(w, h, bpp int, payload []byte) []byte {
	data := make([]byte, 54+len(payload))
	copy(data, "BM")
	binary.LittleEndian.PutUint32(data[10:], 54)
	binary.LittleEndian.PutUint32(data[14:], 40)
	binary.LittleEndian.PutUint32(data[18:], uint32(w))
	binary.LittleEndian.PutUint32(data[22:], uint32(h))
	binary.LittleEndian.PutUint16(data[26:], 1)
	binary.LittleEndian.PutUint16(data[28:], uint16(bpp))
	binary.LittleEndian.PutUint32(data[34:], uint32(len(payload)))
	copy(data[54:], payload)
	return data
}

func TestBMPSizeAndPaletteValidation(t *testing.T) {
	for _, data := range [][]byte{
		testBMP(100000, 100000, 24, nil),
		func() []byte {
			d := testBMP(1, 1, 8, make([]byte, 4))
			binary.LittleEndian.PutUint32(d[46:], 1<<30)
			return d
		}(),
		func() []byte {
			d := testBMP(1, 1, 24, make([]byte, 4))
			binary.LittleEndian.PutUint32(d[14:], 1<<30)
			return d
		}(),
	} {
		if _, err := DecodeImage(data); err == nil {
			t.Fatal("accepted oversized/malformed BMP")
		}
	}
	// biSizeImage is the total size, not a row stride. Both rows must decode.
	data := testBMP(1, 2, 24, []byte{0, 0, 255, 0, 255, 0, 0, 0})
	img, err := DecodeImage(data)
	if err != nil {
		t.Fatal(err)
	}
	r, _, b, _ := img.At(0, 0).RGBA()
	if r != 0 || b != 65535 {
		t.Fatal("incorrect BMP row layout")
	}
}
