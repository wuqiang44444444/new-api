package service

import (
	"bufio"
	"context"
	"encoding/binary"
	"io"
)

// Validate the RIFF container against the staged file length, including metadata
// chunks after the audio. Chunk sizes exclude the pad byte on odd-length chunks.
func validHostedWAV(ctx context.Context, source *bufio.Reader, size int64) bool {
	var header [12]byte
	if _, err := io.ReadFull(source, header[:]); err != nil || string(header[:4]) != "RIFF" ||
		string(header[8:]) != "WAVE" || int64(binary.LittleEndian.Uint32(header[4:8])) != size-8 {
		return false
	}

	var hasFormat, hasData bool
	var frameBytes int64
	for remaining := size - 12; remaining > 0; {
		var chunk [8]byte
		if ctx.Err() != nil || remaining < 8 {
			return false
		}
		if _, err := io.ReadFull(source, chunk[:]); err != nil {
			return false
		}
		length := int64(binary.LittleEndian.Uint32(chunk[4:]))
		padded := length + length%2
		if padded > remaining-8 {
			return false
		}
		remaining -= 8 + padded
		switch string(chunk[:4]) {
		case "fmt ":
			var format [16]byte
			if hasFormat || length < int64(len(format)) {
				return false
			}
			if _, err := io.ReadFull(source, format[:]); err != nil {
				return false
			}
			codec := binary.LittleEndian.Uint16(format[:2])
			channels := int64(binary.LittleEndian.Uint16(format[2:4]))
			rate := binary.LittleEndian.Uint32(format[4:8])
			align := int64(binary.LittleEndian.Uint16(format[12:14]))
			if codec == 0 || channels == 0 || rate == 0 || align == 0 {
				return false
			}
			if codec == 1 || codec == 3 { // PCM and IEEE float have fixed-size frames.
				bits := int64(binary.LittleEndian.Uint16(format[14:]))
				if bits == 0 || align != channels*((bits+7)/8) {
					return false
				}
				frameBytes = align
			}
			hasFormat = true
			padded -= int64(len(format))
		case "data":
			if !hasFormat || length == 0 || (frameBytes > 0 && length%frameBytes != 0) {
				return false
			}
			hasData = true
		}
		if _, err := source.Discard(int(padded)); err != nil {
			return false
		}
	}
	return hasData
}
