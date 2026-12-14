package mp3

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func buildV22Frame(id string, body []byte) []byte {
	var buf bytes.Buffer
	buf.WriteString(id)
	size := len(body)
	buf.WriteByte(byte(size >> 16))
	buf.WriteByte(byte(size >> 8))
	buf.WriteByte(byte(size))
	buf.Write(body)
	return buf.Bytes()
}

func buildID3Header(version byte, payloadLen int) []byte {
	hdr := make([]byte, 10)
	copy(hdr[0:3], "ID3")
	hdr[3] = version
	hdr[6] = byte((payloadLen >> 21) & 0x7f)
	hdr[7] = byte((payloadLen >> 14) & 0x7f)
	hdr[8] = byte((payloadLen >> 7) & 0x7f)
	hdr[9] = byte(payloadLen & 0x7f)
	return hdr
}

func TestID3v22_ReadUpgradeAndAudioPreservation(t *testing.T) {
	img := makeTestJPEG(t, 16, 16)
	mpegAudio := append([]byte{0xFF, 0xFB, 0x90, 0x00}, bytes.Repeat([]byte{0xAA, 0x55}, 32)...)

	var payload bytes.Buffer
	payload.Write(buildV22Frame("TT2", append([]byte{0}, []byte("Speed Trials")...)))
	payload.Write(buildV22Frame("TP1", append([]byte{0}, []byte("Elliott Smith")...)))
	payload.Write(buildV22Frame("TP2", append([]byte{0}, []byte("Elliott Smith")...)))
	payload.Write(buildV22Frame("TAL", append([]byte{0}, []byte("Either/Or")...)))
	payload.Write(buildV22Frame("TYE", append([]byte{0}, []byte("1997")...)))
	payload.Write(buildV22Frame("TCO", append([]byte{0}, []byte("Indie")...)))

	var pic bytes.Buffer
	pic.WriteByte(0)       // ISO-8859-1
	pic.WriteString("JPG") // 3-char format
	pic.WriteByte(0x03)    // Front cover
	pic.WriteString("Cover\x00")
	pic.Write(img)
	payload.Write(buildV22Frame("PIC", pic.Bytes()))

	var fileBuf bytes.Buffer
	fileBuf.Write(buildID3Header(2, payload.Len()))
	fileBuf.Write(payload.Bytes())
	fileBuf.Write(mpegAudio)

	mp3Path := filepath.Join(t.TempDir(), "v22.mp3")
	if err := os.WriteFile(mp3Path, fileBuf.Bytes(), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}

	ed := NewTagEditor()
	tags, err := ed.ReadTags(mp3Path)
	if err != nil {
		t.Fatalf("ReadTags v2.2: %v", err)
	}
	if tags.Title != "Speed Trials" || tags.Artist != "Elliott Smith" || tags.Album != "Either/Or" || tags.Year != 1997 || !bytes.Equal(tags.Artwork, img) {
		t.Fatalf("unexpected v2.2 tags: %+v", tags)
	}

	if err := ed.EditTags(mp3Path, TagUpdates{Lyrics: "New lyrics"}); err != nil {
		t.Fatalf("EditTags upgrade v2.2: %v", err)
	}

	got, err := ed.ReadTags(mp3Path)
	if err != nil {
		t.Fatalf("ReadTags after upgrade: %v", err)
	}
	if got.Title != "Speed Trials" || got.Lyrics != "New lyrics" || !bytes.Equal(got.Artwork, img) {
		t.Fatalf("unexpected tags after upgrade: %+v", got)
	}

	raw, err := os.ReadFile(mp3Path)
	if err != nil || !bytes.HasSuffix(raw, mpegAudio) {
		t.Fatalf("MPEG audio payload was altered during v2.2 upgrade")
	}
}

func TestFallbackEdit_RefusesWhenAudioBoundaryInvalid(t *testing.T) {
	var payload bytes.Buffer
	payload.Write(buildV22Frame("TT2", append([]byte{0}, []byte("Track")...)))

	var fileBuf bytes.Buffer
	fileBuf.Write(buildID3Header(2, payload.Len()))
	fileBuf.Write(payload.Bytes())
	// Non-MPEG ASCII data at tag boundary: EditTags must refuse to rewrite.
	fileBuf.WriteString("NOT_MPEG_AUDIO_DATA_HERE")

	mp3Path := filepath.Join(t.TempDir(), "unsafe.mp3")
	orig := fileBuf.Bytes()
	if err := os.WriteFile(mp3Path, orig, 0644); err != nil {
		t.Fatalf("write: %v", err)
	}

	ed := NewTagEditor()
	if err := ed.EditTags(mp3Path, TagUpdates{Lyrics: "Should fail"}); err == nil {
		t.Fatalf("expected EditTags to refuse when tag boundary does not align with MPEG audio")
	}

	after, _ := os.ReadFile(mp3Path)
	if !bytes.Equal(after, orig) {
		t.Fatalf("file was modified despite failing audio boundary check")
	}
}
