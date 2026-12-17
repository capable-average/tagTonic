package flac

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/capable-average/tagTonic/tags"
	"github.com/go-flac/flacpicture/v2"
	"github.com/go-flac/flacvorbis/v2"
	goflac "github.com/go-flac/go-flac/v2"
)

func createTestFLAC(t *testing.T, perm os.FileMode, audio []byte, setup func(*goflac.File)) string {
	t.Helper()

	// Minimal valid fLaC stream: "fLaC" + 34-byte StreamInfo metadata block + audio frames.
	var buf bytes.Buffer
	buf.WriteString("fLaC")
	buf.Write([]byte{0x80, 0x00, 0x00, 34}) // last=1, type=0 (StreamInfo), len=34
	buf.Write(make([]byte, 34))
	buf.Write(audio)

	parsed, err := goflac.ParseBytes(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("ParseBytes minimal flac: %v", err)
	}
	defer parsed.Close()
	if setup != nil {
		setup(parsed)
	}

	var out bytes.Buffer
	if _, err := parsed.WriteTo(&out); err != nil {
		t.Fatalf("WriteTo flac: %v", err)
	}

	p := filepath.Join(t.TempDir(), "track.flac")
	if err := os.WriteFile(p, out.Bytes(), perm); err != nil {
		t.Fatalf("write flac: %v", err)
	}
	if err := os.Chmod(p, perm); err != nil {
		t.Fatalf("chmod flac: %v", err)
	}
	return p
}

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 120, G: 80, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png encode: %v", err)
	}
	return buf.Bytes()
}

func makeTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("jpeg encode: %v", err)
	}
	return buf.Bytes()
}

func TestReadWriteRoundTrip_PreservesAudioCommentsAndPictures(t *testing.T) {
	audio := []byte{0xFF, 0xF8, 0x69, 0x00, 'F', 'L', 'A', 'C', 'A', 'U', 'D', 'I', 'O'}
	backCover := makeTestJPEG(t, 12, 12)
	oldFront := makeTestJPEG(t, 10, 10)
	newFront := makeTestPNG(t, 800, 600)

	flacPath := createTestFLAC(t, 0640, audio, func(f *goflac.File) {
		cmt := flacvorbis.New()
		_ = cmt.Add("TITLE", "Old Title")
		_ = cmt.Add("ALBUMARTIST", "Main Album Artist")
		_ = cmt.Add("ALBUMARTISTSORT", "Artist, Main Album")
		_ = cmt.Add("TRACKNUMBER", "03")
		_ = cmt.Add("REPLAYGAIN_TRACK_GAIN", "-6.50 dB")
		_ = cmt.Add("DATE", "2004-10-19")
		_ = cmt.Add("UNSYNCEDLYRICS", "Legacy unsynced")
		b := cmt.Marshal()
		f.Meta = append(f.Meta, &b)

		pBack, _ := flacpicture.NewFromImageData(flacpicture.PictureTypeBackCover, "Back", backCover, "image/jpeg")
		pFront, _ := flacpicture.NewFromImageData(flacpicture.PictureTypeFrontCover, "Front", oldFront, "image/jpeg")
		bBack := pBack.Marshal()
		bFront := pFront.Marshal()
		f.Meta = append(f.Meta, &bBack, &bFront)
	})

	ed := NewTagEditor()
	initial, err := ed.ReadTags(flacPath)
	if err != nil {
		t.Fatalf("initial ReadTags: %v", err)
	}
	if initial.Year != 2004 || initial.Lyrics != "Legacy unsynced" || initial.AlbumArtist != "Main Album Artist" || initial.AlbumArtistSort != "Artist, Main Album" {
		t.Fatalf("unexpected initial tags: %+v", initial)
	}

	err = ed.EditTags(flacPath, tags.TagUpdates{
		Title:   "New Title",
		Artist:  "Elliott Smith",
		Album:   "From a Basement on the Hill",
		Genre:   "Indie",
		Year:    2005,
		Lyrics:  "Updated lyrics",
		Artwork: newFront,
	})
	if err != nil {
		t.Fatalf("EditTags: %v", err)
	}

	got, err := ed.ReadTags(flacPath)
	if err != nil {
		t.Fatalf("ReadTags after edit: %v", err)
	}
	if got.Title != "New Title" || got.Artist != "Elliott Smith" || got.Album != "From a Basement on the Hill" || got.Genre != "Indie" || got.Year != 2005 || got.Lyrics != "Updated lyrics" {
		t.Fatalf("unexpected updated tags: %+v", got)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(got.Artwork))
	if err != nil || cfg.Width > 500 || cfg.Height > 500 {
		t.Fatalf("expected resized artwork <= 500x500, got %dx%d (err=%v)", cfg.Width, cfg.Height, err)
	}

	// Verify permissions, audio payload, unrelated Vorbis comments, and back cover are preserved.
	info, err := os.Stat(flacPath)
	if err != nil || info.Mode().Perm() != 0640 {
		t.Fatalf("expected mode 0640 preserved, got %v (err=%v)", info.Mode().Perm(), err)
	}

	parsed, err := goflac.ParseFile(flacPath)
	if err != nil {
		t.Fatalf("ParseFile after edit: %v", err)
	}
	defer parsed.Close()
	gotFrames, err := io.ReadAll(parsed.Frames)
	if err != nil {
		t.Fatalf("read frames: %v", err)
	}
	if !bytes.Equal(gotFrames, audio) {
		t.Fatalf("audio frames altered: got %v, want %v", gotFrames, audio)
	}

	var foundBack, foundFront bool
	var trackNum, replayGain string
	for _, blk := range parsed.Meta {
		switch blk.Type {
		case goflac.VorbisComment:
			cmt, _ := flacvorbis.ParseFromMetaDataBlock(*blk)
			trackNum = firstComment(cmt, "TRACKNUMBER")
			replayGain = firstComment(cmt, "REPLAYGAIN_TRACK_GAIN")
		case goflac.Picture:
			pic, _ := flacpicture.ParseFromMetaDataBlock(*blk)
			if pic.PictureType == flacpicture.PictureTypeBackCover && bytes.Equal(pic.ImageData, backCover) {
				foundBack = true
			}
			if pic.PictureType == flacpicture.PictureTypeFrontCover {
				foundFront = true
			}
		}
	}
	if trackNum != "03" || replayGain != "-6.50 dB" {
		t.Fatalf("unrelated comments lost: TRACKNUMBER=%q REPLAYGAIN=%q", trackNum, replayGain)
	}
	if !foundBack || !foundFront {
		t.Fatalf("expected both back cover (%v) and front cover (%v)", foundBack, foundFront)
	}
}

func TestEditTags_ClearFieldsSymlinkAndInvalidInputs(t *testing.T) {
	audio := []byte{0xFF, 0xF8, 0x69, 0x00, 'A', 'U', 'D'}
	front := makeTestJPEG(t, 10, 10)
	realPath := createTestFLAC(t, 0644, audio, nil)

	linkPath := filepath.Join(t.TempDir(), "link.flac")
	if err := os.Symlink(realPath, linkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	ed := NewTagEditor()
	if err := ed.EditTags(linkPath, tags.TagUpdates{
		Title:   "Track",
		Artist:  "Artist",
		Year:    2020,
		Lyrics:  "Words",
		Artwork: front,
	}); err != nil {
		t.Fatalf("initial EditTags via symlink: %v", err)
	}

	if err := ed.EditTags(linkPath, tags.TagUpdates{
		ClearTitle:   true,
		ClearYear:    true,
		ClearLyrics:  true,
		ClearArtwork: true,
	}); err != nil {
		t.Fatalf("clear EditTags: %v", err)
	}

	got, err := ed.ReadTags(realPath)
	if err != nil {
		t.Fatalf("ReadTags: %v", err)
	}
	if got.Title != "" || got.Year != 0 || got.Lyrics != "" || len(got.Artwork) != 0 {
		t.Fatalf("expected cleared fields, got %+v", got)
	}
	if got.Artist != "Artist" {
		t.Fatalf("expected Artist preserved, got %q", got.Artist)
	}
	if _, err := os.Lstat(linkPath); err != nil {
		t.Fatalf("symlink broken after edit: %v", err)
	}

	if err := ed.EditTags(realPath, tags.TagUpdates{Artwork: []byte("not-an-image")}); err == nil {
		t.Fatalf("expected invalid artwork error")
	}

	badFLAC := filepath.Join(t.TempDir(), "bad.flac")
	_ = os.WriteFile(badFLAC, []byte("NOT_FLAC"), 0644)
	if _, err := ed.ReadTags(badFLAC); err == nil {
		t.Fatalf("expected ReadTags error on non-FLAC file")
	}
}
