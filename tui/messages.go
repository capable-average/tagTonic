package tui

import (
	"github.com/capable-average/tagTonic/fetcher"
	"github.com/capable-average/tagTonic/tags"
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
	RequestID uint64
	FilePath  string
	Tags      *tags.Tags
}

type FileLoadErrorMsg struct {
	RequestID uint64
	FilePath  string
	Error     error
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
	Skipped        bool
	Unavailable    bool
	LyricsOutcome  fetcher.MetadataOutcome
	ArtworkOutcome fetcher.MetadataOutcome
	Error          error
}

type BatchCompleteMsg struct {
	Total       int
	Succeeded   int
	Skipped     int
	Unavailable int
	Failed      int
}

type BatchTagAppliedMsg struct {
	BatchID  uint64
	FilePath string
	Success  bool
	Error    error
}

type StatusTickMsg struct{}
