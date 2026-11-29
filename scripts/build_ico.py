#!/usr/bin/env python3
"""Assemble flint.ico from the per-size PNGs rendered by the app icon test:

    FLINT_APPICON_OUT=internal/ui/assets/icons go test ./internal/ui -run TestAppIconSizesRender
    python3 scripts/build_ico.py internal/ui/assets/icons

Classic layout for maximum compatibility: BMP (DIB) payloads for sizes
<= 64, PNG payloads for 128/256 (PNG icon entries are supported since
Windows Vista). All rasters keep their alpha channel.
"""
import pathlib, struct, sys
from PIL import Image

SIZES = [16, 24, 32, 48, 64, 128, 256]


def dib_bytes(im: Image.Image) -> bytes:
    """32bpp BITMAPINFOHEADER DIB with bottom-up rows plus an AND mask."""
    w, h = im.size
    px = im.load()
    # XOR mask: bottom-up BGRA
    rows = []
    for y in range(h - 1, -1, -1):
        row = bytearray()
        for x in range(w):
            r, g, b, a = px[x, y]
            row += struct.pack("BBBB", b, g, r, a)
        rows.append(bytes(row))
    xor = b"".join(rows)
    # AND mask: 1bpp, bottom-up, rows padded to 32 bits (alpha does the work;
    # all-zero mask = fully opaque per mask, transparency handled by alpha).
    stride = ((w + 31) // 32) * 4
    and_rows = []
    for y in range(h - 1, -1, -1):
        bits = bytearray(stride)
        for x in range(w):
            if px[x, y][3] != 0:
                bits[x // 8] |= 0x80 >> (x % 8)
        and_rows.append(bytes(bits))
    andmask = b"".join(and_rows)
    header = struct.pack(
        "<IiiHHIIiiII",
        40, w, h * 2, 1, 32, 0, len(xor) + len(andmask), 0, 0, 0, 0,
    )
    return header + xor + andmask


def main() -> None:
    if len(sys.argv) != 2:
        sys.exit("usage: build_ico.py <icons-dir>")
    icons = pathlib.Path(sys.argv[1])
    out = icons / "flint.ico"
    payloads = []
    for s in SIZES:
        p = icons / f"flint_{s}.png"
        im = Image.open(p).convert("RGBA")
        if im.size != (s, s):
            sys.exit(f"size mismatch: {p} is {im.size}")
        if s <= 64:
            payloads.append((s, dib_bytes(im)))
        else:
            payloads.append((s, p.read_bytes()))

    entries, offset = b"", 6 + 16 * len(payloads)
    for s, data in payloads:
        wh = 0 if s >= 256 else s
        entries += struct.pack("<BBBBHHII", wh, wh, 0, 0, 1, 32, len(data), offset)
        offset += len(data)
    ico = struct.pack("<HHH", 0, 1, len(payloads)) + entries + b"".join(d for _, d in payloads)
    out.write_bytes(ico)
    print(f"wrote {out} ({len(ico)} bytes, {len(payloads)} images)")


if __name__ == "__main__":
    main()
