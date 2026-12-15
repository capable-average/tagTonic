package tags

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// Tags represents normalized audio metadata read from a supported file.
type Tags struct {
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

// TagUpdates describes metadata mutations to apply to an audio file.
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

// Editor reads and writes metadata tags for audio files.
type Editor interface {
	ReadTags(filePath string) (*Tags, error)
	EditTags(filePath string, updates TagUpdates) error
}

// Router dispatches ReadTags and EditTags calls to format-specific Editors
// based on the lowercase file extension.
type Router struct {
	editors map[string]Editor
}

// NewRouter constructs a Router mapping file extensions (with or without a
// leading dot, matched case-insensitively) to their format-specific Editors.
func NewRouter(byExt map[string]Editor) *Router {
	normalized := make(map[string]Editor, len(byExt))
	for ext, ed := range byExt {
		if ed == nil {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(ext))
		if key == "" {
			continue
		}
		if !strings.HasPrefix(key, ".") {
			key = "." + key
		}
		normalized[key] = ed
	}
	return &Router{editors: normalized}
}

func (r *Router) editorFor(filePath string) (Editor, error) {
	ext := strings.ToLower(filepath.Ext(filePath))
	ed, ok := r.editors[ext]
	if !ok {
		return nil, fmt.Errorf("unsupported audio format %q (supported: %s)", ext, strings.Join(r.SupportedExtensions(), ", "))
	}
	return ed, nil
}

// ReadTags dispatches to the format-specific Editor for filePath.
func (r *Router) ReadTags(filePath string) (*Tags, error) {
	ed, err := r.editorFor(filePath)
	if err != nil {
		return nil, err
	}
	return ed.ReadTags(filePath)
}

// EditTags dispatches to the format-specific Editor for filePath.
func (r *Router) EditTags(filePath string, updates TagUpdates) error {
	ed, err := r.editorFor(filePath)
	if err != nil {
		return err
	}
	return ed.EditTags(filePath, updates)
}

// SupportedExtensions returns the sorted list of lowercase extensions (with
// leading dots) registered on this Router.
func (r *Router) SupportedExtensions() []string {
	exts := make([]string, 0, len(r.editors))
	for ext := range r.editors {
		exts = append(exts, ext)
	}
	sort.Strings(exts)
	return exts
}
