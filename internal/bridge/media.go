package bridge

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
)

const MaxChatMediaBytes = 16 << 20

// Only these types may produce a file invitation. Never use a sender's filename.
func MediaExtension(mime string) string {
	switch mime {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "audio/ogg":
		return ".ogg"
	case "audio/mpeg":
		return ".mp3"
	case "audio/mp4":
		return ".m4a"
	case "audio/aac":
		return ".aac"
	case "audio/amr":
		return ".amr"
	case "video/mp4":
		return ".mp4"
	case "video/3gpp":
		return ".3gp"
	}
	return ""
}

func MediaLimit(mime string) int64 {
	if MediaExtension(mime) == "" {
		return 0
	}
	if strings.HasPrefix(mime, "image/") {
		return MaxChatImageBytes
	}
	return MaxChatMediaBytes
}

func validateChatMedia(data []byte) (string, error) {
	mime := MediaMIME(data)
	if mime == "" {
		return "", errors.New("unsupported or oversized media")
	}
	if strings.HasPrefix(mime, "image/") {
		return ValidateChatImage(data)
	}
	return mime, nil
}

// MediaMIME checks container signatures and bounds, not codec playability.
func MediaMIME(b []byte) string {
	if len(b) < 8 || len(b) > MaxChatMediaBytes {
		return ""
	}
	switch {
	case bytes.HasPrefix(b, []byte("\xff\xd8\xff")) && len(b) <= MaxChatImageBytes:
		return "image/jpeg"
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")) && len(b) <= MaxChatImageBytes:
		return "image/png"
	case string(b[4:8]) == "ftyp":
		return mp4Type(b)
	case bytes.HasPrefix(b, []byte("OggS\x00")) && len(b) >= 28:
		// The first page's lacing table precedes the Opus identification packet.
		off := 27 + int(b[26])
		if b[26] > 0 && b[27] >= 19 && off+int(b[27]) <= len(b) && string(b[off:off+8]) == "OpusHead" {
			return "audio/ogg"
		}
	case bytes.HasPrefix(b, []byte("#!AMR\n")):
		sizes := [...]int{12, 13, 15, 17, 19, 20, 26, 31, 5}
		if mode := (b[6] >> 3) & 15; int(mode) < len(sizes) && len(b) >= 7+sizes[mode] {
			return "audio/amr"
		}
	default:
		return mpegAudioType(b)
	}
	return ""
}

func mpegAudioType(b []byte) string {
	// ID3v2 stores its payload size as four 7-bit integers. A tag alone
	// is not audio, and can prefix either MP3 or ADTS.
	if bytes.HasPrefix(b, []byte("ID3")) {
		if len(b) < 10 || (b[6]|b[7]|b[8]|b[9])&0x80 != 0 {
			return ""
		}
		size := int(b[6])<<21 | int(b[7])<<14 | int(b[8])<<7 | int(b[9])
		if size > len(b)-10 {
			return ""
		}
		b = b[10+size:]
	}
	if len(b) < 7 || b[0] != 0xff || b[1]&0xe0 != 0xe0 {
		return ""
	}
	if b[1]&0xf6 == 0xf0 && (b[2]>>2)&15 < 13 {
		n := int(b[3]&3)<<11 | int(b[4])<<3 | int(b[5]>>5)
		if n > 7 && n <= len(b) {
			return "audio/aac"
		}
	}
	// MPEG Layer III frame size depends on the version, bitrate and sample rate.
	version, rate, index := (b[1]>>3)&3, (b[2]>>2)&3, b[2]>>4
	if b[1]&6 != 2 || version == 1 || rate == 3 || index == 0 || index == 15 {
		return ""
	}
	kbps := [...]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}[index]
	if version != 3 {
		kbps = [...]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}[index]
		if version == 0 { // MPEG-2.5 halves the MPEG-2 sample rate.
			kbps *= 2
		}
	}
	if 144000*kbps/[...]int{44100, 48000, 32000}[rate]+int(b[2]>>1&1) <= len(b) {
		return "audio/mpeg"
	}
	return ""
}

// MP4 audio and video often share the same ftyp brands. Inspect track
// handlers instead, limiting descent to moov/trak/mdia (never scan mdat).
func mp4Type(data []byte) string {
	var audio, video, payload, threeGP bool
	var walk func([]byte, int) bool
	walk = func(b []byte, depth int) bool {
		for len(b) > 0 {
			if len(b) < 8 {
				return false
			}
			header, n := 8, uint64(binary.BigEndian.Uint32(b))
			switch n {
			case 0:
				n = uint64(len(b))
			case 1:
				if len(b) < 16 {
					return false
				}
				header, n = 16, binary.BigEndian.Uint64(b[8:])
			}
			if n < uint64(header) || n > uint64(len(b)) {
				return false
			}
			kind, body := b[4:8], b[header:n]
			switch {
			case depth == 0 && string(kind) == "ftyp":
				if len(body) < 8 {
					return false
				}
				threeGP = string(body[:3]) == "3gp"
			case depth == 0 && string(kind) == "mdat":
				payload = payload || len(body) > 0
			case depth < 3 && string(kind) == [...]string{"moov", "trak", "mdia"}[depth]:
				if !walk(body, depth+1) {
					return false
				}
			case depth == 3 && string(kind) == "hdlr" && len(body) >= 12:
				video = video || string(body[8:12]) == "vide"
				audio = audio || string(body[8:12]) == "soun"
			}
			b = b[n:]
		}
		return true
	}
	if !walk(data, 0) || !payload {
		return ""
	}
	if video {
		if threeGP {
			return "video/3gpp"
		}
		return "video/mp4"
	}
	if audio {
		return "audio/mp4"
	}
	return ""
}
