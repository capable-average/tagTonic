package mp3

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/bogem/id3v2"
)

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 120, G: 40, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func makeTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

func createTestMP3(t *testing.T, perm os.FileMode, audioPayload []byte, setup func(tag *id3v2.Tag)) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.mp3")
	if err := os.WriteFile(path, audioPayload, perm); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	tag, err := id3v2.Open(path, id3v2.Options{Parse: true})
	if err != nil {
		t.Fatalf("open id3: %v", err)
	}
	setup(tag)
	if err := tag.Save(); err != nil {
		tag.Close()
		t.Fatalf("save initial tag: %v", err)
	}
	tag.Close()
	if err := os.Chmod(path, perm); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	return path
}

func TestEditTags_PreservesUnrelatedFramesAndAudio(t *testing.T) {
	audio := []byte("FAKE-MP3-AUDIO-FRAMES-1234567890")
	backCover := makeTestJPEG(t, 12, 12)
	oldFront := makeTestJPEG(t, 10, 10)
	newFront := makeTestPNG(t, 20, 20)

	mp3Path := createTestMP3(t, 0640, audio, func(tag *id3v2.Tag) {
		tag.SetTitle("Song Title")
		tag.SetArtist("Artist Name")
		tag.AddAttachedPicture(id3v2.PictureFrame{
			Encoding:    id3v2.EncodingUTF8,
			MimeType:    "image/jpeg",
			PictureType: id3v2.PTBackCover,
			Description: "Back Cover",
			Picture:     backCover,
		})
		tag.AddAttachedPicture(id3v2.PictureFrame{
			Encoding:    id3v2.EncodingUTF8,
			MimeType:    "image/jpeg",
			PictureType: id3v2.PTFrontCover,
			Description: "Old Front",
			Picture:     oldFront,
		})
		tag.AddUnsynchronisedLyricsFrame(id3v2.UnsynchronisedLyricsFrame{
			Encoding:          id3v2.EncodingUTF8,
			Language:          "spa",
			ContentDescriptor: "Letra",
			Lyrics:            "Hola mundo",
		})
		tag.AddUnsynchronisedLyricsFrame(id3v2.UnsynchronisedLyricsFrame{
			Encoding:          id3v2.EncodingUTF8,
			Language:          "eng",
			ContentDescriptor: "Lyrics",
			Lyrics:            "Old English lyrics",
		})
	})

	editor := NewTagEditor()
	err := editor.EditTags(mp3Path, TagUpdates{
		Lyrics:  "New English lyrics",
		Artwork: newFront,
	})
	if err != nil {
		t.Fatalf("EditTags failed: %v", err)
	}

	// Verify ReadTags returns front cover and English lyrics.
	got, err := editor.ReadTags(mp3Path)
	if err != nil {
		t.Fatalf("ReadTags failed: %v", err)
	}
	if got.Title != "Song Title" || got.Artist != "Artist Name" {
		t.Fatalf("unexpected basic tags: %+v", got)
	}
	if got.Lyrics != "New English lyrics" {
		t.Fatalf("unexpected lyrics: %q", got.Lyrics)
	}
	if !bytes.Equal(got.Artwork, newFront) {
		t.Fatalf("expected front cover to be updated")
	}

	// Verify back cover and Spanish lyrics were preserved.
	tag, err := id3v2.Open(mp3Path, id3v2.Options{Parse: true})
	if err != nil {
		t.Fatalf("reopen id3: %v", err)
	}
	defer tag.Close()

	pics := tag.GetFrames(pictureFrameID(tag))
	if len(pics) != 2 {
		t.Fatalf("expected 2 picture frames (back + front), got %d", len(pics))
	}
	var foundBack, foundNewFront bool
	for _, f := range pics {
		pf := f.(id3v2.PictureFrame)
		if pf.PictureType == id3v2.PTBackCover && bytes.Equal(pf.Picture, backCover) {
			foundBack = true
		}
		if pf.PictureType == id3v2.PTFrontCover && pf.MimeType == "image/png" && bytes.Equal(pf.Picture, newFront) {
			foundNewFront = true
		}
	}
	if !foundBack || !foundNewFront {
		t.Fatalf("picture frames not preserved/updated properly: foundBack=%v foundNewFront=%v", foundBack, foundNewFront)
	}

	lFrames := tag.GetFrames(lyricsFrameID(tag))
	if len(lFrames) != 2 {
		t.Fatalf("expected 2 lyrics frames (spa + eng), got %d", len(lFrames))
	}
	var foundSpa bool
	for _, f := range lFrames {
		lf := f.(id3v2.UnsynchronisedLyricsFrame)
		if lf.Language == "spa" && lf.Lyrics == "Hola mundo" {
			foundSpa = true
		}
	}
	if !foundSpa {
		t.Fatalf("expected Spanish lyrics frame to be preserved")
	}

	// Verify file permissions and audio payload preservation.
	info, err := os.Stat(mp3Path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0640 {
		t.Fatalf("expected perm 0640, got %v", info.Mode().Perm())
	}

	raw, err := os.ReadFile(mp3Path)
	if err != nil {
		t.Fatalf("read file: %v", err)
	}
	if !bytes.HasSuffix(raw, audio) {
		t.Fatalf("audio payload was altered or truncated")
	}

	// Verify no leftover temp files.
	entries, err := os.ReadDir(filepath.Dir(mp3Path))
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected only test.mp3 in temp dir, got %d entries", len(entries))
	}
}

func TestValidateArtwork_RejectsInvalidAndOversizedDimensions(t *testing.T) {
	editor := NewTagEditor()

	if err := editor.ValidateArtwork([]byte("not an image at all")); err == nil {
		t.Fatalf("expected error for non-image data")
	}

	// Craft a PNG header claiming 9000x9000 dimensions without allocating pixels.
	var pngHeader bytes.Buffer
	pngHeader.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	_ = binary.Write(&pngHeader, binary.BigEndian, uint32(13)) // IHDR length
	pngHeader.WriteString("IHDR")
	_ = binary.Write(&pngHeader, binary.BigEndian, uint32(9000))
	_ = binary.Write(&pngHeader, binary.BigEndian, uint32(9000))
	pngHeader.Write([]byte{8, 2, 0, 0, 0})                    // bit depth, color type, etc.
	_ = binary.Write(&pngHeader, binary.BigEndian, uint32(0)) // dummy CRC

	if err := editor.ValidateArtwork(pngHeader.Bytes()); err == nil {
		t.Fatalf("expected error for oversized image dimensions")
	}
}
