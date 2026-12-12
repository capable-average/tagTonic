package tui

import (
	"tagTonic/fetcher"
	"tagTonic/mp3"
)

type Mode int

const (
	FileBrowserMode Mode = iota
	TagEditMode
	FieldEditMode
	LyricsEditMode
	SearchMode
	HelpMode
	BatchTagEditMode
	BatchFieldEditMode
)

type FileLoadedMsg struct {
	FilePath string
	Tags     *mp3.MP3Tags
}

type FileLoadErrorMsg struct {
	FilePath string
	Error    error
}

type ArtworkFetchedMsg struct {
	FilePath string
	Artwork  []byte
	Error    error
}

type LyricsFetchedMsg struct {
	FilePath string
	Lyrics   string
	Error    error
}

type BatchProcessMsg struct {
	BatchID        uint64
	FilePath       string
	Success        bool
	Unavailable    bool
	LyricsOutcome  fetcher.MetadataOutcome
	ArtworkOutcome fetcher.MetadataOutcome
	Error          error
}

type BatchCompleteMsg struct {
	Total       int
	Succeeded   int
	Unavailable int
	Failed      int
}

type BatchTagAppliedMsg struct {
	FilePath string
	Success  bool
	Error    error
}

type StatusTickMsg struct{}
