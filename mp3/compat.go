package mp3

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf16"

	"github.com/bogem/id3v2"
)

const maxSalvageTagBytes = 64 * 1024 * 1024 // 64 MiB

// openTagWithFallback opens an MP3's ID3v2 tag, falling back to strict-bounded
// ID3v2.2 parsing when bogem/id3v2 rejects an ID3v2.2 header.
// When requireAudioBoundary is true (for mutations), it verifies that the original
// tag boundary aligns with MPEG audio before returning a fallback tag.
func openTagWithFallback(filePath string, requireAudioBoundary bool) (*id3v2.Tag, error) {
	tag, err := id3v2.Open(filePath, id3v2.Options{Parse: true})
	if err == nil {
		return tag, nil
	}

	if !errors.Is(err, id3v2.ErrUnsupportedVersion) {
		return nil, err
	}

	f, openErr := os.Open(filePath)
	if openErr != nil {
		return nil, openErr
	}
	defer f.Close()

	info, statErr := f.Stat()
	if statErr != nil {
		return nil, statErr
	}

	var hdr [10]byte
	if _, readErr := io.ReadFull(f, hdr[:]); readErr != nil {
		return nil, err
	}
	if hdr[0] != 'I' || hdr[1] != 'D' || hdr[2] != '3' || hdr[3] != 2 {
		return nil, err
	}

	tagSize := int64(hdr[6]&0x7f)<<21 |
		int64(hdr[7]&0x7f)<<14 |
		int64(hdr[8]&0x7f)<<7 |
		int64(hdr[9]&0x7f)
	origTotalSize := int64(10) + tagSize

	if tagSize <= 0 || tagSize > maxSalvageTagBytes || origTotalSize > info.Size() {
		return nil, fmt.Errorf("%w: invalid tag size %d (file size %d)", err, origTotalSize, info.Size())
	}

	if requireAudioBoundary {
		if bErr := verifyAudioBoundary(f, origTotalSize, info.Size()); bErr != nil {
			return nil, fmt.Errorf("%w: %v", err, bErr)
		}
	}

	if _, seekErr := f.Seek(10, io.SeekStart); seekErr != nil {
		return nil, seekErr
	}
	payload := make([]byte, tagSize)
	if _, readErr := io.ReadFull(f, payload); readErr != nil {
		return nil, readErr
	}

	return parseID3v22Payload(hdr[5], payload)
}

// verifyAudioBoundary checks that origTotalSize points to the start of MPEG audio
// (or optional zero-padding followed by MPEG sync, or EOF) so tag rewrites cannot
// truncate audio or swallow unparsed tag bytes.
func verifyAudioBoundary(f *os.File, origTotalSize, fileSize int64) error {
	if origTotalSize == fileSize {
		return nil
	}
	if _, err := f.Seek(origTotalSize, io.SeekStart); err != nil {
		return err
	}
	var probe [4096]byte
	n, err := f.Read(probe[:])
	if err != nil && err != io.EOF {
		return err
	}
	buf := probe[:n]
	for i := 0; i < len(buf); i++ {
		if buf[i] == 0x00 {
			continue
		}
		if i+1 < len(buf) && buf[i] == 0xFF && (buf[i+1]&0xE0) == 0xE0 {
			return nil
		}
		return fmt.Errorf("expected MPEG audio sync at offset %d (found 0x%02x)", origTotalSize+int64(i), buf[i])
	}
	// All zeros up to EOF (or 4KB of padding) is safe if we reached EOF.
	if origTotalSize+int64(n) == fileSize {
		return nil
	}
	return fmt.Errorf("no MPEG audio sync found near offset %d", origTotalSize)
}

func isValidFrameID(b []byte) bool {
	for _, c := range b {
		if !((c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

var v22ToV24TextID = map[string]string{
	"TT1": "TIT1",
	"TT2": "TIT2",
	"TT3": "TIT3",
	"TP1": "TPE1",
	"TP2": "TPE2",
	"TP3": "TPE3",
	"TP4": "TPE4",
	"TAL": "TALB",
	"TYE": "TDRC",
	"TCO": "TCON",
	"TRK": "TRCK",
	"TPA": "TPOS",
	"TCM": "TCOM",
	"TPB": "TPUB",
	"TCR": "TCOP",
	"TEN": "TENC",
	"TBP": "TBPM",
	"TKE": "TKEY",
	"TLA": "TLAN",
	"TLE": "TLEN",
	"TMT": "TMED",
	"TOA": "TOPE",
	"TOF": "TOFN",
	"TOL": "TOLY",
	"TOR": "TDOR",
	"TOT": "TOAL",
	"TXT": "TEXT",
	"TCP": "TCMP",
	"TSO": "TSOT",
	"TSA": "TSOA",
	"TSP": "TSOP",
	"TS2": "TSO2",
}

func parseID3v22Payload(flags byte, data []byte) (*id3v2.Tag, error) {
	if flags&0xC0 != 0 {
		return nil, fmt.Errorf("%w: unsupported ID3v2.2 flags 0x%02x", id3v2.ErrUnsupportedVersion, flags)
	}

	tag := id3v2.NewEmptyTag()
	pos := 0
	for pos+6 <= len(data) {
		fidBytes := data[pos : pos+3]
		if fidBytes[0] == 0x00 {
			break
		}
		if !isValidFrameID(fidBytes) {
			break
		}

		bodySize := int(data[pos+3])<<16 | int(data[pos+4])<<8 | int(data[pos+5])
		if bodySize < 0 || pos+6+bodySize > len(data) {
			break
		}
		body := data[pos+6 : pos+6+bodySize]
		pos += 6 + bodySize

		fid := string(fidBytes)
		if mapped, ok := v22ToV24TextID[fid]; ok && len(body) >= 1 {
			text := decodeID3Text(body[0], body[1:])
			if text != "" {
				tag.AddTextFrame(mapped, id3v2.EncodingUTF8, text)
			}
			continue
		}

		switch fid {
		case "TXX":
			if len(body) >= 2 {
				desc, val := splitEncodedPair(body[0], body[1:])
				tag.AddUserDefinedTextFrame(id3v2.UserDefinedTextFrame{
					Encoding:    id3v2.EncodingUTF8,
					Description: desc,
					Value:       val,
				})
			}
		case "COM":
			if len(body) >= 4 {
				lang := string(body[1:4])
				desc, text := splitEncodedPair(body[0], body[4:])
				tag.AddCommentFrame(id3v2.CommentFrame{
					Encoding:    id3v2.EncodingUTF8,
					Language:    lang,
					Description: desc,
					Text:        text,
				})
			}
		case "ULT":
			if len(body) >= 4 {
				lang := string(body[1:4])
				desc, lyrics := splitEncodedPair(body[0], body[4:])
				tag.AddUnsynchronisedLyricsFrame(id3v2.UnsynchronisedLyricsFrame{
					Encoding:          id3v2.EncodingUTF8,
					Language:          lang,
					ContentDescriptor: desc,
					Lyrics:            lyrics,
				})
			}
		case "PIC":
			if len(body) >= 6 {
				enc := body[0]
				imgFmt := strings.ToUpper(string(body[1:4]))
				mime := "image/jpeg"
				if imgFmt == "PNG" {
					mime = "image/png"
				}
				picType := body[4]
				desc, picData := splitEncodedBytes(enc, body[5:])
				if len(picData) > 0 {
					tag.AddAttachedPicture(id3v2.PictureFrame{
						Encoding:    id3v2.EncodingUTF8,
						MimeType:    mime,
						PictureType: picType,
						Description: desc,
						Picture:     picData,
					})
				}
			}
		}
	}

	return tag, nil
}

func decodeID3Text(enc byte, raw []byte) string {
	switch enc {
	case 0: // ISO-8859-1
		raw = bytes.TrimRight(raw, "\x00")
		runes := make([]rune, len(raw))
		for i, b := range raw {
			runes[i] = rune(b)
		}
		return string(runes)
	case 1: // UTF-16 with BOM
		if len(raw) < 2 {
			return ""
		}
		var order binary.ByteOrder = binary.LittleEndian
		if raw[0] == 0xFE && raw[1] == 0xFF {
			order = binary.BigEndian
			raw = raw[2:]
		} else if raw[0] == 0xFF && raw[1] == 0xFE {
			raw = raw[2:]
		}
		return decodeUTF16(raw, order)
	case 2: // UTF-16BE without BOM
		return decodeUTF16(raw, binary.BigEndian)
	case 3: // UTF-8
		return string(bytes.TrimRight(raw, "\x00"))
	default:
		return ""
	}
}

func decodeUTF16(raw []byte, order binary.ByteOrder) string {
	n := len(raw) / 2
	u16 := make([]uint16, 0, n)
	for i := 0; i+1 < len(raw); i += 2 {
		v := order.Uint16(raw[i : i+2])
		if v == 0 {
			break
		}
		u16 = append(u16, v)
	}
	return string(utf16.Decode(u16))
}

func splitEncodedPair(enc byte, raw []byte) (string, string) {
	first, rest := splitEncodedBytes(enc, raw)
	return first, decodeID3Text(enc, rest)
}

func splitEncodedBytes(enc byte, raw []byte) (string, []byte) {
	if enc == 1 || enc == 2 {
		for i := 0; i+1 < len(raw); i += 2 {
			if raw[i] == 0 && raw[i+1] == 0 {
				return decodeID3Text(enc, raw[:i]), raw[i+2:]
			}
		}
		return decodeID3Text(enc, raw), nil
	}
	if idx := bytes.IndexByte(raw, 0); idx >= 0 {
		return decodeID3Text(enc, raw[:idx]), raw[idx+1:]
	}
	return decodeID3Text(enc, raw), nil
}
