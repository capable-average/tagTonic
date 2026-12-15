package tags

import (
	"reflect"
	"strings"
	"testing"
)

type stubEditor struct {
	readCalls []string
	editCalls []string
}

func (s *stubEditor) ReadTags(filePath string) (*Tags, error) {
	s.readCalls = append(s.readCalls, filePath)
	return &Tags{Title: filePath}, nil
}

func (s *stubEditor) EditTags(filePath string, _ TagUpdates) error {
	s.editCalls = append(s.editCalls, filePath)
	return nil
}

func TestRouter_DispatchesCaseInsensitivelyAndRejectsUnsupported(t *testing.T) {
	mp3Ed := &stubEditor{}
	flacEd := &stubEditor{}
	r := NewRouter(map[string]Editor{
		"mp3":   mp3Ed,
		".FLAC": flacEd,
	})

	if exts := r.SupportedExtensions(); !reflect.DeepEqual(exts, []string{".flac", ".mp3"}) {
		t.Fatalf("SupportedExtensions() = %v, want [.flac .mp3]", exts)
	}

	if got, err := r.ReadTags("track.MP3"); err != nil || got.Title != "track.MP3" {
		t.Fatalf("ReadTags(.MP3) = (%+v, %v)", got, err)
	}
	if err := r.EditTags("album/song.Flac", TagUpdates{Title: "X"}); err != nil {
		t.Fatalf("EditTags(.Flac) = %v", err)
	}

	if len(mp3Ed.readCalls) != 1 || len(flacEd.editCalls) != 1 {
		t.Fatalf("unexpected dispatch counts: mp3=%v flac=%v", mp3Ed.readCalls, flacEd.editCalls)
	}

	if _, err := r.ReadTags("song.ogg"); err == nil || !strings.Contains(err.Error(), "unsupported audio format") {
		t.Fatalf("expected unsupported audio format error, got %v", err)
	}
}
