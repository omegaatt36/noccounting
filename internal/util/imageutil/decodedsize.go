package imageutil

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
)

// decodedBytes is about what image.Decode allocates for data, read from the
// header alone.
func decodedBytes(data []byte) (int64, error) {
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	pixels := int64(config.Width) * int64(config.Height)
	if format == "jpeg" {
		return jpegBytes(data, pixels)
	}
	if config.ColorModel == color.NRGBA64Model || config.ColorModel == color.RGBA64Model {
		return pixels * 8, nil
	}
	return pixels * 4, nil
}

const (
	jpegBaseline    = 0xc0
	jpegProgressive = 0xc2
	// progressiveFactor: until the last scan is read, the decoder keeps every
	// sample's coefficient as an int32 next to the sample itself.
	progressiveFactor = 5
)

var errNoFrameHeader = errors.New("the JPEG has no frame header")

// jpegBytes finds the frame header, which says how many color samples the image
// has per pixel, from 1.5 for most photos to 3, and whether it is progressive.
func jpegBytes(data []byte, pixels int64) (int64, error) {
	const headerLen = 10 // the marker, the segment's length, precision, height, width and the number of components
	for at := 2; at+headerLen <= len(data); {
		if data[at] != 0xff {
			return 0, errNoFrameHeader
		}
		marker := data[at+1]
		if marker == 0xff { // padding before the marker
			at++
			continue
		}
		if marker < jpegBaseline || marker > jpegProgressive {
			at += 2 + int(binary.BigEndian.Uint16(data[at+2:]))
			continue
		}

		components := data[at+headerLen:]
		count := int(data[at+headerLen-1])
		if len(components) < 3*count {
			return 0, errNoFrameHeader
		}
		var samples, maxAcross, maxDown int64
		for i := range count {
			sampling := components[3*i+1]
			across, down := int64(sampling>>4), int64(sampling&0x0f)
			samples += across * down
			maxAcross, maxDown = max(maxAcross, across), max(maxDown, down)
		}
		if samples == 0 {
			return 0, errNoFrameHeader
		}
		size := pixels * samples / (maxAcross * maxDown)
		if marker == jpegProgressive {
			size *= progressiveFactor
		}
		return size, nil
	}
	return 0, errNoFrameHeader
}
