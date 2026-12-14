package mp3

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bogem/id3v2"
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

func TestID3v22_PreservesExtendedFramesAndRejectsInvalidEncoding(t *testing.T) {
	var payload bytes.Buffer
	payload.Write(buildV22Frame("TT2", append([]byte{0x20}, []byte("Garbled")...)))
	payload.Write(buildV22Frame("TEN", append([]byte{0}, []byte("LAME 3.100")...)))
	payload.Write(buildV22Frame("TBP", append([]byte{0}, []byte("128")...)))

	mpegAudio := []byte{0xFF, 0xFB, 0x90, 0x00, 0x01, 0x02, 0x03, 0x04}
	var fileBuf bytes.Buffer
	fileBuf.Write(buildID3Header(2, payload.Len()))
	fileBuf.Write(payload.Bytes())
	fileBuf.Write(mpegAudio)

	mp3Path := filepath.Join(t.TempDir(), "v22ext.mp3")
	if err := os.WriteFile(mp3Path, fileBuf.Bytes(), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}

	ed := NewTagEditor()
	if err := ed.EditTags(mp3Path, TagUpdates{Lyrics: "Clean lyrics"}); err != nil {
		t.Fatalf("EditTags: %v", err)
	}

	tag, err := id3v2.Open(mp3Path, id3v2.Options{Parse: true})
	if err != nil {
		t.Fatalf("id3v2.Open: %v", err)
	}
	defer tag.Close()

	if tag.Title() != "" {
		t.Fatalf("expected invalid encoding frame to be ignored, got Title=%q", tag.Title())
	}
	if got := tag.GetTextFrame("TENC").Text; got != "LAME 3.100" {
		t.Fatalf("expected TENC preserved as 'LAME 3.100', got %q", got)
	}
	if got := tag.GetTextFrame("TBPM").Text; got != "128" {
		t.Fatalf("expected TBPM preserved as '128', got %q", got)
	}
}

func TestRepairMP3_MapsAttachedPicFallbackAndLeadingDashPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake ffmpeg test is POSIX-only")
	}

	binDir := t.TempDir()
	argsLog := filepath.Join(t.TempDir(), "ffmpeg-args.txt")

	// Prepare a valid minimal ID3v2.3 file that the fake ffmpeg copies as output.
	validTag := id3v2.NewEmptyTag()
	validTag.SetVersion(3)
	validTag.SetTitle("Repaired")
	var validBuf bytes.Buffer
	if _, err := validTag.WriteTo(&validBuf); err != nil {
		t.Fatalf("write tag: %v", err)
	}
	validBuf.Write([]byte{0xFF, 0xFB, 0x90, 0x00})
	validFixture := filepath.Join(t.TempDir(), "valid.mp3")
	if err := os.WriteFile(validFixture, validBuf.Bytes(), 0644); err != nil {
		t.Fatalf("write valid fixture: %v", err)
	}

	// Fake ffmpeg logs invocations, fails when -map 0:v? is present (to test audio-only fallback),
	// and succeeds on the fallback call by copying validFixture to the output path.
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$*\" >> \"" + argsLog + "\"\n" +
		"out=\"\"\n" +
		"for a in \"$@\"; do out=\"$a\"; done\n" +
		"case \"$*\" in\n" +
		"  *\"0:v?\"*) echo \"corrupt pic\" >&2; exit 1 ;;\n" +
		"esac\n" +
		"cp \"" + validFixture + "\" \"$out\"\n"
	ffmpegPath := filepath.Join(binDir, "ffmpeg")
	if err := os.WriteFile(ffmpegPath, []byte(script), 0755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	workDir := t.TempDir()
	target := filepath.Join(workDir, "-leading-dash.mp3")
	if err := os.WriteFile(target, []byte("corrupt"), 0640); err != nil {
		t.Fatalf("write target: %v", err)
	}

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(workDir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	if err := RepairMP3(context.Background(), "-leading-dash.mp3"); err != nil {
		t.Fatalf("RepairMP3: %v", err)
	}

	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat repaired: %v", err)
	}
	if info.Mode().Perm() != 0640 {
		t.Fatalf("expected mode 0640 preserved, got %v", info.Mode().Perm())
	}

	loggedBytes, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("read args log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(loggedBytes)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 ffmpeg calls (0:v? attempt + 0:a fallback), got %d:\n%s", len(lines), string(loggedBytes))
	}
	if !strings.Contains(lines[0], "-map 0:v? -c copy") || !strings.Contains(lines[0], target) {
		t.Fatalf("unexpected first ffmpeg call: %s", lines[0])
	}
	if strings.Contains(lines[1], "0:v?") || !strings.Contains(lines[1], "-c:a copy") {
		t.Fatalf("unexpected fallback ffmpeg call: %s", lines[1])
	}
}
