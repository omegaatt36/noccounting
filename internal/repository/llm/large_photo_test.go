package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"runtime"
	"strings"
	"testing"
)

func TestOCRSendsAPhotoTooLargeToDecodeAsItIs(t *testing.T) {
	var photo bytes.Buffer
	if err := jpeg.Encode(&photo, image.NewYCbCr(image.Rect(0, 0, 16, 16), image.YCbCrSubsampleRatio420), nil); err != nil {
		t.Fatal(err)
	}
	frameHeader := bytes.Index(photo.Bytes(), []byte{0xff, 0xc0, 0})
	if frameHeader < 0 {
		t.Fatal("no frame header")
	}
	binary.BigEndian.PutUint16(photo.Bytes()[frameHeader+5:], 16320)
	binary.BigEndian.PutUint16(photo.Bytes()[frameHeader+7:], 12240)

	transport := &spyTransport{content: `{"summary":"x","currency":"JPY","total":100}`}
	analyzer := NewAnalyzer("https://example.test", "key", "model")
	analyzer.httpClient.Transport = transport
	if _, err := analyzer.Analyze(context.Background(), photo.Bytes()); err != nil {
		t.Fatal(err)
	}

	url := transport.request.Messages[1].Content[1].ImageURL.URL
	if want := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(photo.Bytes()); url != want {
		t.Error("the photo was not sent as it is")
	}
}

type drainingTransport struct{}

func (drainingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if _, err := io.Copy(io.Discard, req.Body); err != nil {
		return nil, err
	}
	answer := `{"choices":[{"message":{"content":"{\"summary\":\"x\",\"currency\":\"JPY\",\"total\":100}"}}]}`
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(answer)), Header: make(http.Header)}, nil
}

func TestOCRCopiesALargeFileOnce(t *testing.T) {
	heic := append([]byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00mif1heic"), make([]byte, 8<<20)...)
	analyzer := NewAnalyzer("https://example.test", "key", "model")
	analyzer.httpClient.Transport = drainingTransport{}

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if _, err := analyzer.Analyze(context.Background(), heic); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)

	// Base64 makes 11 MB of it, which the race detector's build allocates twice.
	if used, limit := after.TotalAlloc-before.TotalAlloc, uint64(24<<20); used > limit {
		t.Errorf("sending an 8 MB file took %d MB, want at most %d MB", used>>20, limit>>20)
	}
}
