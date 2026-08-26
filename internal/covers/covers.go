package covers

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/tikugato/trackdown-backend/internal/media"
)

const (
	blurWidth  = "64"
	blurSigma  = "8"
	holdFor    = 5 * time.Minute
	fetchLimit = 8 << 20
	timeout    = 10 * time.Second
)

const ContentType = "image/jpeg"

type Store struct {
	client    *http.Client
	userAgent string
	cache     *media.Cache
}

func NewStore(userAgent string) *Store {
	return &Store{
		client:    &http.Client{Timeout: timeout},
		userAgent: userAgent,
		cache:     media.NewCache(holdFor),
	}
}

func (s *Store) Blurred(ctx context.Context, sourceURL string) ([]byte, error) {
	if held, ok := s.cache.Get(sourceURL); ok {
		return held, nil
	}
	original, err := s.download(ctx, sourceURL)
	if err != nil {
		return nil, err
	}
	blurred, err := media.Pipe(ctx, original,
		"-i", "pipe:0",
		"-vf", "scale="+blurWidth+":-1,gblur=sigma="+blurSigma,
		"-frames:v", "1",
		"-f", "image2pipe",
		"-vcodec", "mjpeg",
		"pipe:1",
	)
	if err != nil {
		return nil, fmt.Errorf("blur cover: %w", err)
	}
	s.cache.Put(sourceURL, blurred)
	return blurred, nil
}

func (s *Store) download(ctx context.Context, sourceURL string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build cover request: %w", err)
	}
	request.Header.Set("User-Agent", s.userAgent)

	response, err := s.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("fetch cover: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cover source returned %s", response.Status)
	}
	return io.ReadAll(io.LimitReader(response.Body, fetchLimit))
}
