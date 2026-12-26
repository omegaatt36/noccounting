package imageutil

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"sync"

	"golang.org/x/image/draw"
	// A receipt sent as a file can be WebP, as an Android screenshot often is.
	_ "golang.org/x/image/webp"
)

// maxDecodedBytes is the most memory an image may take once decoded. A few
// megabytes of file can hold hundreds of megapixels. This is enough for a
// 60-megapixel camera; a phone's 108-megapixel mode is over it.
const maxDecodedBytes = 128 << 20

// ErrTooLarge is an image that would take more than maxDecodedBytes to decode.
var ErrTooLarge = errors.New("the image is too large to decode")

// decoding is held while an image is decoded and scaled, which takes far more
// memory than its file does: photos sent together go through one at a time.
var decoding sync.Mutex

// ResizeAndCompress caps the shorter side at maxShort and the longer at maxLong, then encodes JPEG at the given quality.
// The shorter side leads because a receipt is long and narrow: capping the longer side alone would leave its text a few pixels tall.
// An image within both limits is still re-encoded, for a consistent format and no metadata.
func ResizeAndCompress(data []byte, maxShort, maxLong, quality int) ([]byte, error) {
	size, err := decodedBytes(data)
	if err != nil {
		return nil, fmt.Errorf("read image header: %w", err)
	}
	if size > maxDecodedBytes {
		return nil, fmt.Errorf("%w: it takes %d MB", ErrTooLarge, size>>20)
	}

	decoding.Lock()
	defer decoding.Unlock()

	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode image: %w", err)
	}

	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	scale := min(1,
		float64(maxShort)/float64(min(w, h)),
		float64(maxLong)/float64(max(w, h)),
	)
	if scale < 1 {
		img = shrink(img, max(1, int(float64(w)*scale+0.5)), max(1, int(float64(h)*scale+0.5)))
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, fmt.Errorf("encode JPEG: %w", err)
	}
	return buf.Bytes(), nil
}

// bandSize is how many rows or columns shrink scales at a time.
const bandSize = 16

// shrink scales src with Catmull-Rom, first its width and then its height, a
// band at a time. Scaling both at once makes the kernel scaler hold 32 bytes for
// every source row and target column: 330 MB for a 48-megapixel photo, over
// four times what the photo itself takes. A pass that keeps a side's length
// copies along it exactly, so the bands leave no seams.
func shrink(src image.Image, w, h int) image.Image {
	from := src.Bounds()
	narrow := image.NewRGBA(image.Rect(0, 0, w, from.Dy()))
	across := draw.CatmullRom.NewScaler(w, bandSize, from.Dx(), bandSize)
	for y := 0; y < from.Dy(); y += bandSize {
		band := image.Rect(0, y, w, min(y+bandSize, from.Dy()))
		across.Scale(narrow, band, src, image.Rect(from.Min.X, from.Min.Y+band.Min.Y, from.Max.X, from.Min.Y+band.Max.Y), draw.Src, nil)
	}

	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	down := draw.CatmullRom.NewScaler(bandSize, h, bandSize, from.Dy())
	for x := 0; x < w; x += bandSize {
		right := min(x+bandSize, w)
		down.Scale(dst, image.Rect(x, 0, right, h), narrow, image.Rect(x, 0, right, from.Dy()), draw.Src, nil)
	}
	return dst
}
