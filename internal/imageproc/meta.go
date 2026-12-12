package imageproc

import (
	"bytes"
	"errors"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/imageparse"
)

// Orientation returns the EXIF orientation (1 to 8) of a JPEG, PNG or
// WebP, 1 if it has none.
func Orientation(b []byte) int {
	return imageparse.OrientationBytes(b)
}

// orient turns img upright for an EXIF orientation.
func orient(img image.Image, o int) image.Image {
	if o <= 1 || o > 8 {
		return img
	}
	b := img.Bounds()
	src, ok := img.(*image.NRGBA)
	if !ok {
		src = image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		draw.Draw(src, src.Bounds(), img, b.Min, draw.Src)
	}
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	minX, minY := src.Bounds().Min.X, src.Bounds().Min.Y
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
			si := src.PixOffset(minX+x, minY+y)
			di := dst.PixOffset(dx, dy)
			copy(dst.Pix[di:di+4], src.Pix[si:si+4])
		}
	}
	return dst
}

// StripMetadata removes metadata that may reveal where and when a photo
// was taken (EXIF, XMP, text chunks) from an image a client sent, keeping
// its pixels. An image whose EXIF turns it is re-encoded upright instead,
// since dropping the orientation alone would leave it on its side: a JPEG
// at high quality, a PNG or a WebP as PNG (there is no WebP encoder).
func StripMetadata(b []byte) ([]byte, error) {
	p := Acquire()
	defer p.Release()
	return p.StripMetadata(b)
}

// StripMetadata reuses an existing admission while validating an upload.
func (p *Permit) StripMetadata(b []byte) ([]byte, error) {
	return p.StripDecodedMetadata(b, nil, Sniff(b))
}

// StripDecodedMetadata strips metadata from b, reusing an already-decoded
// upright image produced by p.Decode when orientation requires re-encoding so
// large rotated images are not decoded twice.
func (p *Permit) StripDecodedMetadata(b []byte, img image.Image, f pb.ImageFormat) ([]byte, error) {
	p.checkActive()
	if f == pb.ImageFormat_IMAGE_FORMAT_UNSPECIFIED {
		f = Sniff(b)
	}
	if Orientation(b) != 1 {
		if img == nil {
			var err error
			img, f, err = p.Decode(b, DefaultLimits)
			if err != nil {
				return nil, err
			}
		}
		var buf bytes.Buffer
		var err error
		if f == pb.ImageFormat_IMAGE_FORMAT_JPEG {
			err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95})
		} else {
			err = png.Encode(&buf, img)
		}
		if err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}
	var expected imageparse.Format
	switch f {
	case pb.ImageFormat_IMAGE_FORMAT_JPEG:
		expected = imageparse.FormatJPEG
	case pb.ImageFormat_IMAGE_FORMAT_PNG:
		expected = imageparse.FormatPNG
	case pb.ImageFormat_IMAGE_FORMAT_WEBP:
		expected = imageparse.FormatWebP
	case pb.ImageFormat_IMAGE_FORMAT_GIF:
		expected = imageparse.FormatGIF
	default:
		return nil, ErrFormat
	}
	out, errCode := imageparse.StripBytes(b, expected)
	if errCode != 0 {
		if errCode == imageparse.ErrCodeUnsupported {
			return nil, ErrFormat
		}
		return nil, errCorrupt
	}
	return out, nil
}

var errCorrupt = errors.New("imageproc: malformed image")
