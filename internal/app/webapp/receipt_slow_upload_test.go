package webapp

import (
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/omegaatt36/noccounting/domain"
)

// pausedReader stalls once partway, as an upload on a weak connection does.
type pausedReader struct {
	body  io.Reader
	pause time.Duration
	reads int
}

func (p *pausedReader) Read(b []byte) (int, error) {
	if p.reads++; p.reads == 2 {
		time.Sleep(p.pause) //nolint:forbidigo // The stall is what the server's own timeouts run into.
	}
	return p.body.Read(b[:min(len(b), 1024)])
}

func TestReceiptPhotosOutlastTheServerReadTimeout(t *testing.T) {
	for _, path := range []string{"/api/receipt/analyze", "/api/expense/receipt?id=1&trip_id=3"} {
		t.Run(path, func(t *testing.T) {
			server := scanServer(t, stubAnalyzer{result: &domain.ReceiptAnalysis{Total: 650, Currency: domain.CurrencyJPY}})

			body, contentType := photoBody(t, 8<<10)
			resp, err := http.Post(server.URL+path, contentType, &pausedReader{body: body, pause: 600 * time.Millisecond})
			if err != nil {
				t.Fatalf("the upload was cut off: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				answer, _ := io.ReadAll(resp.Body)
				t.Errorf("status = %d %s, want the photo accepted", resp.StatusCode, answer)
			}
		})
	}
}
