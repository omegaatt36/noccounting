package imageutil

import (
	"net/http"
	"slices"
)

// heifBrands are the ISO-BMFF brands of HEIC and HEIF photos, as an iPhone saves them.
var heifBrands = []string{"heic", "heix", "hevc", "hevx", "heim", "heis", "mif1", "msf1"}

// ContentType is http.DetectContentType, which does not know HEIC, the format
// an iPhone saves photos in and sends when a photo goes as a file.
func ContentType(data []byte) string {
	if len(data) >= 12 && string(data[4:8]) == "ftyp" && slices.Contains(heifBrands, string(data[8:12])) {
		return "image/heic"
	}
	return http.DetectContentType(data)
}
