package mp3

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/bogem/id3v2"
	"github.com/h2non/filetype"
	"golang.org/x/image/draw"
)

const (
	maxArtworkBytes     = 5 * 1024 * 1024 // 5MB
	maxArtworkDimension = 8000
	maxArtworkPixels    = 64_000_000
)

type TagUpdates struct {
	Title        string
	Artist       string
	Album        string
	Genre        string
	Year         int
	Lyrics       string
	Artwork      []byte
	ClearTitle   bool
	ClearArtist  bool
	ClearAlbum   bool
	ClearGenre   bool
	ClearYear    bool
	ClearLyrics  bool
	ClearArtwork bool
}

type MP3Tags struct {
	Title           string
	Artist          string
	AlbumArtist     string
	Album           string
	Genre           string
	Year            int
	Lyrics          string
	Artwork         []byte
	TitleSort       string `json:"-"`
	ArtistSort      string `json:"-"`
	AlbumArtistSort string `json:"-"`
	AlbumSort       string `json:"-"`
}

type TagEditor interface {
	ReadTags(filePath string) (*MP3Tags, error)
	EditTags(filePath string, updates TagUpdates) error
	ValidateArtwork(data []byte) error
	ResizeArtwork(data []byte, maxWidth, maxHeight int) ([]byte, error)
}

type tagEditor struct {
	maxArtworkSize int
	enableResize   bool
}

func NewTagEditor() TagEditor {
	return NewTagEditorWithOptions(500, true)
}

// NewTagEditorWithOptions creates a TagEditor configured with artwork resize bounds.
func NewTagEditorWithOptions(maxArtworkSize int, enableResize bool) TagEditor {
	if maxArtworkSize <= 0 {
		maxArtworkSize = 500
	}
	return &tagEditor{
		maxArtworkSize: maxArtworkSize,
		enableResize:   enableResize,
	}
}

func pictureFrameID(tag *id3v2.Tag) string {
	if id := tag.CommonID("Attached picture"); id != "" {
		return id
	}
	return "APIC"
}

func lyricsFrameID(tag *id3v2.Tag) string {
	if id := tag.CommonID("Unsynchronised lyrics/text transcription"); id != "" {
		return id
	}
	return "USLT"
}

func isDefaultLyricsFrame(lf id3v2.UnsynchronisedLyricsFrame) bool {
	return lf.Language == "" || lf.Language == "eng" || lf.Language == "XXX"
}

func updateOrClearTextFrame(tag *id3v2.Tag, commonDesc, value string, clear bool) {
	id := tag.CommonID(commonDesc)
	if id == "" {
		return
	}
	if clear {
		tag.DeleteFrames(id)
		return
	}
	if value != "" {
		tag.AddTextFrame(id, tag.DefaultEncoding(), value)
	}
}

func (te *tagEditor) ReadTags(filePath string) (*MP3Tags, error) {
	tag, err := openTagWithFallback(filePath, false)
	if err != nil {
		return nil, fmt.Errorf("failed to open file: %w", err)
	}
	defer tag.Close()

	year := 0
	if yearStr := tag.Year(); yearStr != "" {
		if yearInt, err := strconv.Atoi(yearStr); err == nil {
			year = yearInt
		}
	}

	albumArtistID := tag.CommonID("Band/Orchestra/Accompaniment")
	if albumArtistID == "" {
		albumArtistID = "TPE2"
	}

	tags := &MP3Tags{
		Title:           tag.Title(),
		Artist:          tag.Artist(),
		AlbumArtist:     tag.GetTextFrame(albumArtistID).Text,
		Album:           tag.Album(),
		Genre:           tag.Genre(),
		Year:            year,
		TitleSort:       tag.GetTextFrame("TSOT").Text,
		ArtistSort:      tag.GetTextFrame("TSOP").Text,
		AlbumArtistSort: tag.GetTextFrame("TSO2").Text,
		AlbumSort:       tag.GetTextFrame("TSOA").Text,
	}

	if lyricsFrames := tag.GetFrames(lyricsFrameID(tag)); len(lyricsFrames) > 0 {
		var fallback string
		for _, f := range lyricsFrames {
			if lf, ok := f.(id3v2.UnsynchronisedLyricsFrame); ok {
				if fallback == "" {
					fallback = lf.Lyrics
				}
				if isDefaultLyricsFrame(lf) {
					tags.Lyrics = lf.Lyrics
					break
				}
			}
		}
		if tags.Lyrics == "" {
			tags.Lyrics = fallback
		}
	}

	frames := tag.GetFrames(pictureFrameID(tag))
	var fallbackArt []byte
	for _, f := range frames {
		if pf, ok := f.(id3v2.PictureFrame); ok {
			if fallbackArt == nil {
				fallbackArt = pf.Picture
			}
			if pf.PictureType == id3v2.PTFrontCover {
				tags.Artwork = pf.Picture
				break
			}
		}
	}
	if len(tags.Artwork) == 0 && len(fallbackArt) > 0 {
		tags.Artwork = fallbackArt
	}

	return tags, nil
}

func (te *tagEditor) EditTags(filePath string, updates TagUpdates) error {
	// Validate and prepare artwork before opening/mutating any frames.
	var preparedArtwork []byte
	if len(updates.Artwork) > 0 {
		if err := te.ValidateArtwork(updates.Artwork); err != nil {
			return fmt.Errorf("invalid artwork: %w", err)
		}
		if te.enableResize {
			resized, err := te.ResizeArtwork(updates.Artwork, te.maxArtworkSize, te.maxArtworkSize)
			if err != nil {
				return fmt.Errorf("invalid artwork: %w", err)
			}
			preparedArtwork = resized
		} else {
			preparedArtwork = updates.Artwork
		}
	}

	tag, err := openTagWithFallback(filePath, true)
	if err != nil {
		return fmt.Errorf("failed to open file: %w", err)
	}
	tagClosed := false
	defer func() {
		if !tagClosed {
			tag.Close()
		}
	}()

	// Update or clear basic text tags
	updateOrClearTextFrame(tag, "Title", updates.Title, updates.ClearTitle)
	updateOrClearTextFrame(tag, "Artist", updates.Artist, updates.ClearArtist)
	updateOrClearTextFrame(tag, "Album/Movie/Show title", updates.Album, updates.ClearAlbum)
	updateOrClearTextFrame(tag, "Content type", updates.Genre, updates.ClearGenre)
	yearStr := ""
	if updates.Year != 0 {
		yearStr = strconv.Itoa(updates.Year)
	}
	updateOrClearTextFrame(tag, "Year", yearStr, updates.ClearYear)

	if updates.ClearLyrics || updates.Lyrics != "" {
		lID := lyricsFrameID(tag)
		existingLyrics := tag.GetFrames(lID)
		tag.DeleteFrames(lID)
		// Preserve non-default language lyrics frames.
		for _, f := range existingLyrics {
			if lf, ok := f.(id3v2.UnsynchronisedLyricsFrame); ok && !isDefaultLyricsFrame(lf) {
				tag.AddUnsynchronisedLyricsFrame(lf)
			}
		}
		if updates.Lyrics != "" {
			tag.AddUnsynchronisedLyricsFrame(id3v2.UnsynchronisedLyricsFrame{
				Encoding:          id3v2.EncodingUTF8,
				Language:          "eng",
				ContentDescriptor: "Lyrics",
				Lyrics:            updates.Lyrics,
			})
		}
	}

	if updates.ClearArtwork || len(preparedArtwork) > 0 {
		pID := pictureFrameID(tag)
		existingPics := tag.GetFrames(pID)
		tag.DeleteFrames(pID)
		// Preserve unrelated attached pictures (back cover, booklet, artist photo, etc.).
		for _, f := range existingPics {
			if pf, ok := f.(id3v2.PictureFrame); ok && pf.PictureType != id3v2.PTFrontCover {
				tag.AddAttachedPicture(pf)
			}
		}
		if len(preparedArtwork) > 0 {
			tag.AddAttachedPicture(id3v2.PictureFrame{
				Encoding:    id3v2.EncodingUTF8,
				MimeType:    getMIMEType(preparedArtwork),
				PictureType: id3v2.PTFrontCover,
				Description: "Cover Art",
				Picture:     preparedArtwork,
			})
		}
	}

	if err := saveTagAtomically(filePath, tag); err != nil {
		return fmt.Errorf("failed to save tags: %w", err)
	}
	tagClosed = true

	return nil
}

func readOriginalID3v2Size(f *os.File) (int64, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	var hdr [10]byte
	n, err := io.ReadFull(f, hdr[:])
	if err == io.EOF || err == io.ErrUnexpectedEOF || n < 10 {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if hdr[0] != 'I' || hdr[1] != 'D' || hdr[2] != '3' {
		return 0, nil
	}
	tagSize := (int64(hdr[6]&0x7f) << 21) |
		(int64(hdr[7]&0x7f) << 14) |
		(int64(hdr[8]&0x7f) << 7) |
		int64(hdr[9]&0x7f)
	total := int64(10) + tagSize
	if hdr[5]&0x10 != 0 {
		total += 10 // ID3v2.4 footer
	}
	return total, nil
}

func saveTagAtomically(filePath string, tag *id3v2.Tag) error {
	targetPath := filePath
	if info, err := os.Lstat(filePath); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if resolved, err := filepath.EvalSymlinks(filePath); err == nil {
			targetPath = resolved
		}
	}

	origFile, err := os.Open(targetPath)
	if err != nil {
		return err
	}
	origInfo, err := origFile.Stat()
	if err != nil {
		origFile.Close()
		return err
	}

	origTagSize, err := readOriginalID3v2Size(origFile)
	if err != nil {
		origFile.Close()
		return err
	}
	if _, err := origFile.Seek(origTagSize, io.SeekStart); err != nil {
		origFile.Close()
		return err
	}

	dir := filepath.Dir(targetPath)
	tmpFile, err := os.CreateTemp(dir, ".tagtonic-*.tmp")
	if err != nil {
		origFile.Close()
		return err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			tmpFile.Close()
			os.Remove(tmpPath)
		}
	}()

	if err := tmpFile.Chmod(origInfo.Mode()); err != nil {
		origFile.Close()
		return err
	}

	if _, err := tag.WriteTo(tmpFile); err != nil {
		origFile.Close()
		return err
	}

	buf := make([]byte, 128*1024)
	if _, err := io.CopyBuffer(tmpFile, origFile, buf); err != nil {
		origFile.Close()
		return err
	}

	if err := tmpFile.Sync(); err != nil {
		origFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		origFile.Close()
		return err
	}

	origFile.Close()
	tag.Close()

	if err := os.Rename(tmpPath, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (te *tagEditor) ValidateArtwork(data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("artwork is empty")
	}
	if len(data) > maxArtworkBytes {
		return fmt.Errorf("artwork exceeds %d bytes", maxArtworkBytes)
	}
	kind, err := filetype.Match(data)
	if err != nil {
		return fmt.Errorf("failed to determine file type: %w", err)
	}
	if kind.Extension != "jpg" && kind.Extension != "jpeg" && kind.Extension != "png" {
		return fmt.Errorf("unsupported artwork format: %s (expected jpg or png)", kind.Extension)
	}

	if err := validateImageDimensions(data); err != nil {
		return err
	}

	return nil
}

func validateImageDimensions(data []byte) error {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("failed to decode image header: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return fmt.Errorf("invalid image dimensions: %dx%d", cfg.Width, cfg.Height)
	}
	if cfg.Width > maxArtworkDimension || cfg.Height > maxArtworkDimension {
		return fmt.Errorf("image dimensions %dx%d exceed maximum %dx%d", cfg.Width, cfg.Height, maxArtworkDimension, maxArtworkDimension)
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxArtworkPixels {
		return fmt.Errorf("image pixel count %d exceeds maximum %d", int64(cfg.Width)*int64(cfg.Height), maxArtworkPixels)
	}
	return nil
}

func (te *tagEditor) ResizeArtwork(data []byte, maxWidth, maxHeight int) ([]byte, error) {
	if err := validateImageDimensions(data); err != nil {
		return nil, err
	}

	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("failed to decode image: %w", err)
	}

	bounds := img.Bounds()
	width := bounds.Dx()
	height := bounds.Dy()

	if width <= maxWidth && height <= maxHeight {
		return data, nil
	}

	ratio := float64(width) / float64(height)
	var newWidth, newHeight int

	if ratio > 1 {
		newWidth = maxWidth
		newHeight = int(float64(maxWidth) / ratio)
	} else {
		newHeight = maxHeight
		newWidth = int(float64(maxHeight) * ratio)
	}
	if newWidth < 1 {
		newWidth = 1
	}
	if newHeight < 1 {
		newHeight = 1
	}

	resized := image.NewRGBA(image.Rect(0, 0, newWidth, newHeight))
	draw.CatmullRom.Scale(resized, resized.Bounds(), img, bounds, draw.Over, nil)

	var buf bytes.Buffer
	switch format {
	case "jpeg":
		err = jpeg.Encode(&buf, resized, &jpeg.Options{Quality: 90})
	case "png":
		err = png.Encode(&buf, resized)
	default:
		err = jpeg.Encode(&buf, resized, &jpeg.Options{Quality: 90})
	}

	if err != nil {
		return nil, fmt.Errorf("failed to encode resized image: %w", err)
	}

	return buf.Bytes(), nil
}

func getMIMEType(data []byte) string {
	kind, _ := filetype.Match(data)
	switch kind.Extension {
	case "jpg", "jpeg":
		return "image/jpeg"
	case "png":
		return "image/png"
	default:
		return "image/jpeg"
	}
}
