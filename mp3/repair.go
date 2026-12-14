package mp3

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/bogem/id3v2"
)

// CheckFFmpeg verifies that ffmpeg is available in PATH.
func CheckFFmpeg() error {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return fmt.Errorf("ffmpeg not found in PATH (required for --repair): %w", err)
	}
	return nil
}

// RepairMP3 losslessly remuxes an MP3's audio stream using ffmpeg (-c:a copy)
// into a clean ID3v2.3 container, preserving parsed metadata and file permissions.
func RepairMP3(ctx context.Context, filePath string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := CheckFFmpeg(); err != nil {
		return err
	}

	targetPath := filePath
	if info, err := os.Lstat(filePath); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if resolved, err := filepath.EvalSymlinks(filePath); err == nil {
			targetPath = resolved
		}
	}

	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return err
	}

	origInfo, err := os.Stat(absTarget)
	if err != nil {
		return err
	}

	dir := filepath.Dir(absTarget)
	tmpFile, err := os.CreateTemp(dir, ".tagtonic-repair-*.mp3")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	tmpFile.Close()

	cleanup := true
	defer func() {
		if cleanup {
			os.Remove(tmpPath)
		}
	}()

	// Preserve audio and any valid attached picture stream (0:v?) losslessly;
	// fall back to audio-only copy if a corrupted picture stream fails remuxing.
	err = runFFmpegRepair(ctx, absTarget, tmpPath, true)
	if err != nil && ctx.Err() == nil {
		err = runFFmpegRepair(ctx, absTarget, tmpPath, false)
	}
	if err != nil {
		return err
	}

	tmpInfo, err := os.Stat(tmpPath)
	if err != nil || tmpInfo.Size() == 0 {
		return fmt.Errorf("ffmpeg produced an empty output file")
	}

	// Verify bogem/id3v2 can now parse the repaired file cleanly.
	tag, err := id3v2.Open(tmpPath, id3v2.Options{Parse: true})
	if err != nil {
		return fmt.Errorf("repaired file still failed ID3 validation: %w", err)
	}
	tag.Close()

	if err := os.Chmod(tmpPath, origInfo.Mode()); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, absTarget); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func runFFmpegRepair(ctx context.Context, srcPath, dstPath string, includeAttachedPic bool) error {
	args := []string{
		"-v", "error",
		"-y",
		"-i", srcPath,
		"-map", "0:a",
	}
	if includeAttachedPic {
		args = append(args, "-map", "0:v?", "-c", "copy")
	} else {
		args = append(args, "-c:a", "copy")
	}
	args = append(args,
		"-map_metadata", "0",
		"-id3v2_version", "3",
		dstPath,
	)

	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := bytes.TrimSpace(stderr.Bytes())
		if len(msg) > 0 {
			return fmt.Errorf("ffmpeg repair failed: %w (%s)", err, string(msg))
		}
		return fmt.Errorf("ffmpeg repair failed: %w", err)
	}
	return nil
}
