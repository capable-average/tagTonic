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

func TestEditTags_ResizeClearAndSymlink(t *testing.T) {
	audio := []byte("AUDIO-PAYLOAD")
	backCover := makeTestJPEG(t, 12, 12)
	largePNG := makeTestPNG(t, 800, 600)

	targetPath := createTestMP3(t, 0644, audio, func(tag *id3v2.Tag) {
		tag.AddAttachedPicture(id3v2.PictureFrame{
			Encoding:    id3v2.EncodingUTF8,
			MimeType:    "image/jpeg",
			PictureType: id3v2.PTBackCover,
			Description: "Back",
			Picture:     backCover,
		})
		tag.AddUnsynchronisedLyricsFrame(id3v2.UnsynchronisedLyricsFrame{
			Encoding:          id3v2.EncodingUTF8,
			Language:          "spa",
			ContentDescriptor: "Letra",
			Lyrics:            "Hola",
		})
	})

	// Edit through a symlink and verify symlink is preserved.
	linkPath := filepath.Join(filepath.Dir(targetPath), "link.mp3")
	if err := os.Symlink(targetPath, linkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	editor := NewTagEditor()
	if err := editor.EditTags(linkPath, TagUpdates{Artwork: largePNG}); err != nil {
		t.Fatalf("EditTags resize failed: %v", err)
	}

	if info, err := os.Lstat(linkPath); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected symlink to remain intact, err=%v", err)
	}

	tags, err := editor.ReadTags(targetPath)
	if err != nil {
		t.Fatalf("ReadTags: %v", err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(tags.Artwork))
	if err != nil {
		t.Fatalf("decode resized artwork: %v", err)
	}
	if cfg.Width > 500 || cfg.Height > 500 {
		t.Fatalf("expected resized artwork <= 500x500, got %dx%d", cfg.Width, cfg.Height)
	}

	// Clear front cover and English lyrics; back cover and Spanish lyrics must remain.
	if err := editor.EditTags(targetPath, TagUpdates{ClearArtwork: true, ClearLyrics: true}); err != nil {
		t.Fatalf("EditTags clear failed: %v", err)
	}
	tag, err := id3v2.Open(targetPath, id3v2.Options{Parse: true})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer tag.Close()
	if pics := tag.GetFrames(pictureFrameID(tag)); len(pics) != 1 || pics[0].(id3v2.PictureFrame).PictureType != id3v2.PTBackCover {
		t.Fatalf("expected only back cover to remain after ClearArtwork, got %d frames", len(pics))
	}
	if lFrames := tag.GetFrames(lyricsFrameID(tag)); len(lFrames) != 1 || lFrames[0].(id3v2.UnsynchronisedLyricsFrame).Language != "spa" {
		t.Fatalf("expected only Spanish lyrics to remain after ClearLyrics, got %d frames", len(lFrames))
	}
}

func TestEditTags_TruncatedImageBodyFailsSafely(t *testing.T) {
	audio := []byte("AUDIO-SAFE")
	mp3Path := createTestMP3(t, 0644, audio, func(tag *id3v2.Tag) {
		tag.SetTitle("Keep Me")
	})

	validPNG := makeTestPNG(t, 600, 600)
	// Truncate mid-IDAT so header/dimensions are valid but full decode fails.
	truncated := validPNG[:len(validPNG)/2]

	editor := NewTagEditor()
	if err := editor.EditTags(mp3Path, TagUpdates{Artwork: truncated}); err == nil {
		t.Fatalf("expected EditTags to fail on truncated image body")
	}

	tags, err := editor.ReadTags(mp3Path)
	if err != nil {
		t.Fatalf("ReadTags: %v", err)
	}
	if tags.Title != "Keep Me" || len(tags.Artwork) != 0 {
		t.Fatalf("expected original MP3 tags to remain untouched, got %+v", tags)
	}
}

func TestReadTags_ReadsAlbumArtist(t *testing.T) {
	mp3Path := createTestMP3(t, 0644, []byte("AUDIO-PAYLOAD-123456"), func(tag *id3v2.Tag) {
		tag.SetArtist("Track Artist feat. Guest")
		id := tag.CommonID("Band/Orchestra/Accompaniment")
		if id == "" {
			id = "TPE2"
		}
		tag.AddTextFrame(id, id3v2.EncodingUTF8, "Album Artist")
	})

	tags, err := NewTagEditor().ReadTags(mp3Path)
	if err != nil {
		t.Fatalf("ReadTags: %v", err)
	}
	if tags.AlbumArtist != "Album Artist" {
		t.Fatalf("expected AlbumArtist 'Album Artist', got %q", tags.AlbumArtist)
	}
}

func TestEditTags_RepeatedUpdatesMalformedAndUnwritableDir(t *testing.T) {
	audio := []byte("AUDIO-PAYLOAD-REPEAT")
	mp3Path := createTestMP3(t, 0644, audio, func(tag *id3v2.Tag) {
		tag.SetTitle("V1")
	})

	editor := NewTagEditor()
	for _, tc := range []struct {
		title string
		year  int
	}{
		{"V2", 2021},
		{"V3", 2022},
		{"V4", 2023},
	} {
		if err := editor.EditTags(mp3Path, TagUpdates{Title: tc.title, Year: tc.year}); err != nil {
			t.Fatalf("repeated EditTags (%s): %v", tc.title, err)
		}
		got, err := editor.ReadTags(mp3Path)
		if err != nil {
			t.Fatalf("ReadTags (%s): %v", tc.title, err)
		}
		if got.Title != tc.title || got.Year != tc.year {
			t.Fatalf("got (%q, %d), want (%q, %d)", got.Title, got.Year, tc.title, tc.year)
		}
	}

	raw, err := os.ReadFile(mp3Path)
	if err != nil || !bytes.HasSuffix(raw, audio) {
		t.Fatalf("audio payload corrupted after repeated updates")
	}

	// Non-existent / malformed file.
	if _, err := editor.ReadTags(filepath.Join(t.TempDir(), "missing.mp3")); err == nil {
		t.Fatalf("expected ReadTags error on missing file")
	}
	badFile := filepath.Join(t.TempDir(), "short.mp3")
	_ = os.WriteFile(badFile, []byte("ID3"), 0644)
	if _, err := editor.ReadTags(badFile); err == nil {
		t.Fatalf("expected ReadTags error on malformed short file")
	}

	// Unwritable directory (skip if running as root).
	if os.Geteuid() != 0 {
		roDir := t.TempDir()
		roFile := filepath.Join(roDir, "ro.mp3")
		if err := os.WriteFile(roFile, audio, 0644); err != nil {
			t.Fatalf("write roFile: %v", err)
		}
		if err := os.Chmod(roDir, 0555); err != nil {
			t.Fatalf("chmod roDir: %v", err)
		}
		defer os.Chmod(roDir, 0755)
		if err := editor.EditTags(roFile, TagUpdates{Title: "Fail"}); err == nil {
			t.Fatalf("expected EditTags error in read-only directory")
		}
	}
}

func TestEditTags_ClearsTextAndYearFields(t *testing.T) {
	audio := []byte("AUDIO-PAYLOAD-CLEAR")
	mp3Path := createTestMP3(t, 0644, audio, func(tag *id3v2.Tag) {
		tag.SetTitle("Title")
		tag.SetArtist("Artist")
		tag.SetAlbum("Album")
		tag.SetGenre("Rock")
		tag.SetYear("2020")
	})

	editor := NewTagEditor()
	err := editor.EditTags(mp3Path, TagUpdates{
		ClearTitle: true,
		ClearAlbum: true,
		ClearYear:  true,
	})
	if err != nil {
		t.Fatalf("EditTags clear failed: %v", err)
	}

	got, err := editor.ReadTags(mp3Path)
	if err != nil {
		t.Fatalf("ReadTags: %v", err)
	}
	if got.Title != "" || got.Album != "" || got.Year != 0 {
		t.Fatalf("expected Title, Album, Year cleared, got %+v", got)
	}
	if got.Artist != "Artist" || got.Genre != "Rock" {
		t.Fatalf("expected Artist and Genre preserved, got %+v", got)
	}
}

func TestReadTags_ReadsSortFrames(t *testing.T) {
	mp3Path := createTestMP3(t, 0644, []byte("AUDIO-SORT"), func(tag *id3v2.Tag) {
		tag.AddTextFrame("TSOT", id3v2.EncodingUTF8, "Song, The")
		tag.AddTextFrame("TSOP", id3v2.EncodingUTF8, "Doe, Jane")
		tag.AddTextFrame("TSO2", id3v2.EncodingUTF8, "Smith, Elliott")
		tag.AddTextFrame("TSOA", id3v2.EncodingUTF8, "Moon, New")
	})

	tags, err := NewTagEditor().ReadTags(mp3Path)
	if err != nil {
		t.Fatalf("ReadTags: %v", err)
	}
	if tags.TitleSort != "Song, The" {
		t.Fatalf("TitleSort = %q, want %q", tags.TitleSort, "Song, The")
	}
	if tags.ArtistSort != "Doe, Jane" {
		t.Fatalf("ArtistSort = %q, want %q", tags.ArtistSort, "Doe, Jane")
	}
	if tags.AlbumArtistSort != "Smith, Elliott" {
		t.Fatalf("AlbumArtistSort = %q, want %q", tags.AlbumArtistSort, "Smith, Elliott")
	}
	if tags.AlbumSort != "Moon, New" {
		t.Fatalf("AlbumSort = %q, want %q", tags.AlbumSort, "Moon, New")
	}
}

func BenchmarkResizeArtwork(b *testing.B) {
	img := image.NewRGBA(image.Rect(0, 0, 1200, 1200))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		b.Fatalf("encode: %v", err)
	}
	data := buf.Bytes()
	editor := NewTagEditor()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := editor.ResizeArtwork(data, 500, 500); err != nil {
			b.Fatalf("ResizeArtwork: %v", err)
		}
	}
}
