package imageutil

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"runtime"
	"runtime/debug"
	"sync"
	"testing"
	"time"

	"golang.org/x/image/draw"
)

func jpegOf(t *testing.T, img image.Image) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, nil); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// peakHeap is the most memory the heap held while work ran. The collector runs
// often meanwhile, so that what is no longer needed hardly counts.
func peakHeap(work func()) uint64 {
	defer debug.SetGCPercent(debug.SetGCPercent(10))
	runtime.GC()

	stop, peak := make(chan struct{}), make(chan uint64)
	go func() {
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		var most uint64
		for {
			var stats runtime.MemStats
			runtime.ReadMemStats(&stats)
			most = max(most, stats.HeapAlloc)
			select {
			case <-tick.C:
			case <-stop:
				peak <- most
				return
			}
		}
	}()
	work()
	close(stop)
	return <-peak
}

func TestResizeOfPhotosSentTogetherStaysWithinMemory(t *testing.T) {
	photo := jpegOf(t, image.NewYCbCr(image.Rect(0, 0, 1400, 1900), image.YCbCrSubsampleRatio420))

	peak := peakHeap(func() {
		var photos sync.WaitGroup
		for range 3 {
			photos.Go(func() {
				if _, err := ResizeAndCompress(photo, 1280, 4096, 85); err != nil {
					t.Error(err)
				}
			})
		}
		photos.Wait()
	})

	// One of these takes 4 MB decoded. Scaling it in one go held 78 MB more,
	// and three were scaled at once.
	const limit = 45 << 20
	if peak > limit {
		t.Errorf("three 2.7-megapixel photos held %d MB, want at most %d MB", peak>>20, limit>>20)
	}
	t.Logf("three 2.7-megapixel photos held %d MB", peak>>20)
}

func TestShrinkMatchesScalingInOneGo(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 0))
	rgba := image.NewRGBA(image.Rect(0, 0, 331, 517))
	photo := image.NewYCbCr(image.Rect(0, 0, 330, 520), image.YCbCrSubsampleRatio420)
	draw.Draw(rgba, rgba.Bounds(), image.White, image.Point{}, draw.Src)
	for range 400 { // strokes a few pixels wide, as print is in a photo
		x, y := random.IntN(331), random.IntN(517)
		stroke := image.Rect(x, y, x+3+random.IntN(20), y+3+random.IntN(4))
		draw.Draw(rgba, stroke, image.Black, image.Point{}, draw.Src)
	}
	for i := range photo.Y {
		photo.Y[i] = uint8(128 + random.IntN(100))
	}

	for _, tt := range []struct {
		name string
		src  image.Image
		w, h int
	}{
		{"several bands each way", rgba, 150, 234},
		{"barely smaller", rgba, 330, 515},
		{"a photo's color samples", photo, 97, 153},
		{"a part of an image", rgba.SubImage(image.Rect(13, 21, 300, 400)), 143, 189},
	} {
		t.Run(tt.name, func(t *testing.T) {
			want := image.NewRGBA(image.Rect(0, 0, tt.w, tt.h))
			draw.CatmullRom.Scale(want, want.Bounds(), tt.src, tt.src.Bounds(), draw.Src, nil)
			got := shrink(tt.src, tt.w, tt.h).(*image.RGBA)

			var worst, total int
			for i := range want.Pix {
				diff := int(got.Pix[i]) - int(want.Pix[i])
				diff = max(diff, -diff)
				worst, total = max(worst, diff), total+diff
			}
			mean := float64(total) / float64(len(want.Pix))
			t.Logf("mean difference %.3f, largest %d of 255", mean, worst)
			if mean > 1 {
				t.Errorf("mean difference %.2f, want at most 1", mean)
			}
		})
	}
}

func TestDecodedBytes(t *testing.T) {
	area := image.Rect(0, 0, 160, 80)
	const pixels = 160 * 80
	encodedPNG := func(img image.Image) []byte {
		var out bytes.Buffer
		if err := png.Encode(&out, img); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	photo := jpegOf(t, image.NewYCbCr(area, image.YCbCrSubsampleRatio420))
	progressive := bytes.Clone(photo)
	progressive[frameHeader(t, photo)+1] = jpegProgressive

	for _, tt := range []struct {
		name string
		data []byte
		want int64
	}{
		{"a photo has 1.5 samples a pixel", photo, pixels * 3 / 2},
		{"a gray JPEG has one", jpegOf(t, image.NewGray(area)), pixels},
		{"a progressive JPEG keeps its coefficients", progressive, pixels * 3 / 2 * 5},
		{"PNG", encodedPNG(image.NewRGBA(area)), pixels * 4},
		{"PNG with 16 bits a channel", encodedPNG(halfClear(area)), pixels * 8},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := decodedBytes(tt.data)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("decodedBytes = %d, want %d", got, tt.want)
			}
		})
	}
}

func halfClear(area image.Rectangle) image.Image {
	img := image.NewNRGBA64(area)
	img.Set(0, 0, color.NRGBA64{R: 1, A: 0x8000})
	return img
}

// frameHeader is where the marker of data's frame header is.
func frameHeader(t *testing.T, data []byte) int {
	t.Helper()
	at := bytes.Index(data, []byte{0xff, jpegBaseline, 0})
	if at < 0 {
		t.Fatal("no frame header")
	}
	return at
}

func TestResizeRefusesWhatWouldTakeTooMuchMemory(t *testing.T) {
	data := jpegOf(t, image.NewYCbCr(image.Rect(0, 0, 16, 16), image.YCbCrSubsampleRatio420))
	header := frameHeader(t, data)
	binary.BigEndian.PutUint16(data[header+5:], 12000)
	binary.BigEndian.PutUint16(data[header+7:], 9000)

	if _, err := ResizeAndCompress(data, 1280, 4096, 85); !errors.Is(err, ErrTooLarge) {
		t.Errorf("err = %v, want ErrTooLarge", err)
	}
}
