package audio

import (
	"context"
	"strconv"
	"time"

	"github.com/tikugato/trackdown-backend/internal/media"
)

const opusBitrate = "64k"

func transcode(ctx context.Context, source, destination string) error {
	return media.Run(ctx,
		"-i", source,
		"-map_metadata", "-1",
		"-c:a", "libopus",
		"-b:a", opusBitrate,
		"-ac", "1",
		"-f", "opus",
		"-y", destination,
	)
}

func cut(ctx context.Context, source string, offset, length time.Duration) ([]byte, error) {
	return media.Pipe(ctx, nil,
		"-ss", seconds(offset),
		"-t", seconds(length),
		"-i", source,
		"-c", "copy",
		"-f", "opus",
		"pipe:1",
	)
}

func seconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', 3, 64)
}
