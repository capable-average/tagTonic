package flac

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/capable-average/tagTonic/tags"
	"github.com/go-flac/flacpicture/v2"
	"github.com/go-flac/flacvorbis/v2"
	goflac "github.com/go-flac/go-flac/v2"
)

type tagEditor struct {
	maxArtworkSize int
	enableResize   bool
}

// NewTagEditor creates a FLAC tags.Editor with default artwork resizing (500px).
func NewTagEditor() tags.Editor {
	return NewTagEditorWithOptions(500, true)
}

// NewTagEditorWithOptions creates a FLAC tags.Editor configured with artwork resize bounds.
func NewTagEditorWithOptions(maxArtworkSize int, enableResize bool) tags.Editor {
	if maxArtworkSize <= 0 {
		maxArtworkSize = 500
	}
	return &tagEditor{
		maxArtworkSize: maxArtworkSize,
		enableResize:   enableResize,
	}
}

func (te *tagEditor) ReadTags(filePath string) (*tags.Tags, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open file: %w", err)
	}
	defer f.Close()

	parsed, err := goflac.ParseMetadata(f)
	if err != nil {
		return nil, fmt.Errorf("failed to parse FLAC metadata: %w", err)
	}

	out := &tags.Tags{}
	var fallbackArt []byte

	for _, block := range parsed.Meta {
		switch block.Type {
		case goflac.VorbisComment:
			cmt, err := flacvorbis.ParseFromMetaDataBlock(*block)
			if err != nil {
				continue
			}
			out.Title = firstComment(cmt, "TITLE")
			out.Artist = firstComment(cmt, "ARTIST")
			out.AlbumArtist = firstComment(cmt, "ALBUMARTIST", "ALBUM ARTIST")
			out.Album = firstComment(cmt, "ALBUM")
			out.Genre = firstComment(cmt, "GENRE")
			out.Year = parseYear(firstComment(cmt, "DATE", "YEAR"))
			out.Lyrics = firstComment(cmt, "LYRICS", "UNSYNCEDLYRICS")
			out.TitleSort = firstComment(cmt, "TITLESORT")
			out.ArtistSort = firstComment(cmt, "ARTISTSORT")
			out.AlbumArtistSort = firstComment(cmt, "ALBUMARTISTSORT")
			out.AlbumSort = firstComment(cmt, "ALBUMSORT")
		case goflac.Picture:
			pic, err := flacpicture.ParseFromMetaDataBlock(*block)
			if err != nil || len(pic.ImageData) == 0 {
				continue
			}
			if fallbackArt == nil {
				fallbackArt = pic.ImageData
			}
			if pic.PictureType == flacpicture.PictureTypeFrontCover && len(out.Artwork) == 0 {
				out.Artwork = pic.ImageData
			}
		}
	}

	if len(out.Artwork) == 0 && len(fallbackArt) > 0 {
		out.Artwork = fallbackArt
	}

	return out, nil
}

func (te *tagEditor) EditTags(filePath string, updates tags.TagUpdates) error {
	var preparedArtwork []byte
	if len(updates.Artwork) > 0 {
		var err error
		preparedArtwork, err = tags.PrepareArtwork(updates.Artwork, te.maxArtworkSize, te.enableResize)
		if err != nil {
			return fmt.Errorf("invalid artwork: %w", err)
		}
	}

	targetPath := resolveSymlink(filePath)
	parsed, err := goflac.ParseFile(targetPath)
	if err != nil {
		return fmt.Errorf("failed to parse FLAC file: %w", err)
	}
	parsedClosed := false
	defer func() {
		if !parsedClosed {
			parsed.Close()
		}
	}()

	var cmt *flacvorbis.MetaDataBlockVorbisComment
	cmtIdx := -1
	for i, block := range parsed.Meta {
		if block.Type == goflac.VorbisComment {
			if parsedCmt, err := flacvorbis.ParseFromMetaDataBlock(*block); err == nil {
				cmt = parsedCmt
				cmtIdx = i
				break
			}
		}
	}
	if cmt == nil {
		cmt = flacvorbis.New()
	}

	if err := setOrClearComment(cmt, "TITLE", updates.Title, updates.ClearTitle); err != nil {
		return err
	}
	if err := setOrClearComment(cmt, "ARTIST", updates.Artist, updates.ClearArtist); err != nil {
		return err
	}
	if err := setOrClearComment(cmt, "ALBUM", updates.Album, updates.ClearAlbum); err != nil {
		return err
	}
	if err := setOrClearComment(cmt, "GENRE", updates.Genre, updates.ClearGenre); err != nil {
		return err
	}
	if updates.ClearYear {
		removeComments(cmt, "DATE", "YEAR")
	} else if updates.Year != 0 {
		if err := setOrClearComment(cmt, "DATE", strconv.Itoa(updates.Year), false); err != nil {
			return err
		}
	}
	if updates.ClearLyrics || updates.Lyrics != "" {
		removeComments(cmt, "LYRICS", "UNSYNCEDLYRICS")
		if updates.Lyrics != "" {
			if err := cmt.Add("LYRICS", updates.Lyrics); err != nil {
				return err
			}
		}
	}

	marshaledCmt := cmt.Marshal()
	if cmtIdx >= 0 {
		parsed.Meta[cmtIdx] = &marshaledCmt
	} else if len(cmt.Comments) > 0 {
		parsed.Meta = append(parsed.Meta, &marshaledCmt)
	}

	if updates.ClearArtwork || len(preparedArtwork) > 0 {
		filtered := make([]*goflac.MetaDataBlock, 0, len(parsed.Meta)+1)
		for _, block := range parsed.Meta {
			if block.Type == goflac.Picture {
				if pic, err := flacpicture.ParseFromMetaDataBlock(*block); err != nil || pic.PictureType != flacpicture.PictureTypeFrontCover {
					filtered = append(filtered, block)
				}
				continue
			}
			filtered = append(filtered, block)
		}
		if len(preparedArtwork) > 0 {
			pic, err := flacpicture.NewFromImageData(
				flacpicture.PictureTypeFrontCover,
				"Cover Art",
				preparedArtwork,
				tags.DetectArtworkMIME(preparedArtwork),
			)
			if err != nil {
				return fmt.Errorf("failed to encode FLAC picture: %w", err)
			}
			block := pic.Marshal()
			filtered = append(filtered, &block)
		}
		parsed.Meta = filtered
	}

	if err := saveAtomically(targetPath, parsed, &parsedClosed); err != nil {
		return fmt.Errorf("failed to save FLAC tags: %w", err)
	}
	return nil
}

func saveAtomically(targetPath string, parsed *goflac.File, parsedClosed *bool) error {
	origInfo, err := os.Stat(targetPath)
	if err != nil {
		return err
	}

	dir := filepath.Dir(targetPath)
	tmpFile, err := os.CreateTemp(dir, ".tagtonic-flac-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			os.Remove(tmpPath)
		}
	}()

	if _, err := parsed.WriteTo(tmpFile); err != nil {
		tmpFile.Close()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		tmpFile.Close()
		return err
	}
	if err := tmpFile.Chmod(origInfo.Mode()); err != nil {
		tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	// Close source file handle before renaming over targetPath (required on Windows).
	_ = parsed.Close()
	*parsedClosed = true
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func resolveSymlink(filePath string) string {
	if info, err := os.Lstat(filePath); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if resolved, err := filepath.EvalSymlinks(filePath); err == nil {
			return resolved
		}
	}
	return filePath
}

func firstComment(cmt *flacvorbis.MetaDataBlockVorbisComment, keys ...string) string {
	for _, key := range keys {
		for _, entry := range cmt.Comments {
			k, v, ok := strings.Cut(entry, "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), key) && v != "" {
				return v
			}
		}
	}
	return ""
}

func removeComments(cmt *flacvorbis.MetaDataBlockVorbisComment, keys ...string) {
	kept := cmt.Comments[:0]
	for _, entry := range cmt.Comments {
		k, _, ok := strings.Cut(entry, "=")
		drop := false
		if ok {
			trimmed := strings.TrimSpace(k)
			for _, key := range keys {
				if strings.EqualFold(trimmed, key) {
					drop = true
					break
				}
			}
		}
		if !drop {
			kept = append(kept, entry)
		}
	}
	cmt.Comments = kept
}

func setOrClearComment(cmt *flacvorbis.MetaDataBlockVorbisComment, key, val string, clear bool) error {
	if clear {
		removeComments(cmt, key)
		return nil
	}
	if val != "" {
		removeComments(cmt, key)
		return cmt.Add(key, val)
	}
	return nil
}

func parseYear(dateStr string) int {
	dateStr = strings.TrimSpace(dateStr)
	if len(dateStr) < 4 {
		return 0
	}
	y, err := strconv.Atoi(dateStr[:4])
	if err != nil || y < 0 {
		return 0
	}
	return y
}
