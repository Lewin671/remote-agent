package imageproc

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"testing"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/imageparse"
)

func TestJPEGSegmentSkipsFillBytesAndStandaloneMarkers(t *testing.T) {
	// Build a minimal valid JPEG with 0xFF fill bytes and a standalone TEM (0x01)
	// + RST0 (0xD0) marker before the APP1 EXIF orientation=6 segment.
	base := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	base.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, base, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	b := raw.Bytes()

	// Build minimal little-endian TIFF EXIF with orientation=6.
	exif := []byte{
		'E', 'x', 'i', 'f', 0, 0,
		'I', 'I', 42, 0, 8, 0, 0, 0,
		1, 0, // 1 IFD entry
		0x12, 0x01, 3, 0, 1, 0, 0, 0, 6, 0, 0, 0, // Orientation = 6
		0, 0, 0, 0,
	}
	var withStandalone bytes.Buffer
	withStandalone.Write([]byte{0xFF, 0xD8})       // SOI
	withStandalone.Write([]byte{0xFF, 0xFF, 0x01}) // fill byte + standalone TEM (0x01)
	withStandalone.Write([]byte{0xFF, 0xD0})       // standalone RST0
	withStandalone.Write([]byte{0xFF, 0xFF, 0xE1}) // fill byte + APP1
	_ = binary.Write(&withStandalone, binary.BigEndian, uint16(len(exif)+2))
	withStandalone.Write(exif)
	withStandalone.Write(b[2:]) // rest of JPEG

	if got := Orientation(withStandalone.Bytes()); got != 6 {
		t.Fatalf("Orientation with fill/standalone markers = %d, want 6", got)
	}

	// Build a stdlib-decodable JPEG with 0xFF fill bytes before APP1 EXIF orientation=6
	// and verify Decode + StripDecodedMetadata without double-decoding.
	var seg bytes.Buffer
	seg.Write([]byte{0xFF, 0xD8})             // SOI
	seg.Write([]byte{0xFF, 0xFF, 0xFF, 0xE1}) // 0xFF fill bytes + APP1
	_ = binary.Write(&seg, binary.BigEndian, uint16(len(exif)+2))
	seg.Write(exif)
	seg.Write(b[2:])

	if got := Orientation(seg.Bytes()); got != 6 {
		t.Fatalf("Orientation with fill bytes = %d, want 6", got)
	}

	p := Acquire()
	defer p.Release()
	img, fmtGot, err := p.Decode(seg.Bytes(), DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	if fmtGot != pb.ImageFormat_IMAGE_FORMAT_JPEG {
		t.Fatalf("format = %v, want JPEG", fmtGot)
	}
	// Orientation 6 swaps 4x2 -> 2x4.
	if img.Bounds().Dx() != 2 || img.Bounds().Dy() != 4 {
		t.Fatalf("oriented bounds = %v, want 2x4", img.Bounds())
	}
	clean, err := p.StripDecodedMetadata(seg.Bytes(), img, fmtGot)
	if err != nil {
		t.Fatal(err)
	}
	if Orientation(clean) != 1 {
		t.Fatalf("cleaned Orientation = %d, want 1", Orientation(clean))
	}
	_, w, h, err := Config(clean)
	if err != nil || w != 2 || h != 4 {
		t.Fatalf("cleaned Config = (%dx%d, %v), want 2x4", w, h, err)
	}
}

func TestOrientReusesNRGBAWithNonZeroMinBounds(t *testing.T) {
	// Sub-image with non-zero Min bounds exercises direct *image.NRGBA reuse.
	backing := image.NewNRGBA(image.Rect(0, 0, 6, 6))
	backing.SetNRGBA(2, 3, color.NRGBA{R: 10, G: 20, B: 30, A: 255})
	sub := backing.SubImage(image.Rect(2, 3, 5, 5)).(*image.NRGBA) // 3x2, top-left is (2,3)

	rot := orient(sub, 6).(*image.NRGBA) // 90 deg CW: (0,0) moves to (h-1, 0) = (1, 0)
	if rot.Bounds().Dx() != 2 || rot.Bounds().Dy() != 3 {
		t.Fatalf("rotated bounds = %v, want 2x3", rot.Bounds())
	}
	got := rot.NRGBAAt(1, 0)
	want := color.NRGBA{R: 10, G: 20, B: 30, A: 255}
	if got != want {
		t.Fatalf("pixel at (1,0) = %+v, want %+v", got, want)
	}
}

func TestStripPNGAndWebPRejectOversizedChunkLengths(t *testing.T) {
	// PNG with 0x7FFFFFFF chunk length must be rejected cleanly without overflow.
	pngBad := []byte("\x89PNG\r\n\x1a\n\x7f\xff\xff\xffIHDR\x00\x00\x00\x00")
	if _, errCode := imageparse.StripBytes(pngBad, imageparse.FormatPNG); errCode == 0 {
		t.Fatal("stripPNG accepted huge chunk length")
	}
	// WebP with 0x7FFFFFFF chunk length must be rejected cleanly without overflow.
	webpBad := []byte("RIFF\x10\x00\x00\x00WEBPVP8 \xff\xff\xff\x7f")
	if _, errCode := imageparse.StripBytes(webpBad, imageparse.FormatWebP); errCode == 0 {
		t.Fatal("stripWebP accepted huge chunk length")
	}
}
