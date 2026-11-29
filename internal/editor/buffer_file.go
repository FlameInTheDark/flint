package editor

import (
	"bytes"
	"io"
	"os"
)

// Bound reads before allocating: slicing an os.ReadFile result would retain
// the entire backing allocation, even for a multi-GB binary.
const maxHexBytes = 16 << 20
const maxImageBytes = 96 << 20
const binaryProbeBytes = 8192

// OpenBuffer loads editable text, supported images or a bounded, read-only
// hex view. A NUL in the first 8KB is the binary detection heuristic.
func OpenBuffer(path string) (*Buffer, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	probe := make([]byte, binaryProbeBytes)
	n, err := io.ReadFull(f, probe)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return nil, err
	}
	probe = probe[:n]
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	name := baseName(path)
	var data []byte
	if IsImageName(name) {
		// LimitReader remains authoritative if the file grows after Stat.
		info, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if info.Size() <= maxImageBytes {
			data, err = io.ReadAll(io.LimitReader(f, maxImageBytes+1))
			if err != nil {
				return nil, err
			}
			if len(data) <= maxImageBytes {
				if img, err := DecodeImage(data); err == nil {
					b := NewBuffer(path, name, "")
					b.Kind, b.Image = KindImage, img
					return b, nil
				}
			}
		}
		if info.Size() > maxImageBytes || len(data) > maxImageBytes {
			// Oversized images must not fall through to an unbounded text read.
			return openHexBuffer(f, path, name)
		}
	}
	if isBinaryData(probe) {
		return openHexBuffer(f, path, name)
	}
	if data == nil {
		data, err = io.ReadAll(f)
		if err != nil {
			return nil, err
		}
	}
	return NewBuffer(path, name, string(data)), nil
}

func openHexBuffer(f *os.File, path, name string) (*Buffer, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxHexBytes+1))
	if err != nil {
		return nil, err
	}
	b := NewBuffer(path, name, "")
	b.Kind = KindHex
	b.DataTruncated = len(data) > maxHexBytes
	b.Data = data[:min(len(data), maxHexBytes)]
	return b, nil
}

func isBinaryData(data []byte) bool {
	return bytes.IndexByte(data[:min(len(data), binaryProbeBytes)], 0) >= 0
}
