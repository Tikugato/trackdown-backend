package avatars

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tikugato/trackdown-backend/internal/media"
)

const (
	ContentType = "image/png"
	fetchLimit  = 8 << 20
	timeout     = 10 * time.Second
	keyLength   = 64
	fileMode    = 0o644
	dirMode     = 0o755
	edgePixels  = 128
)

var edge = strconv.Itoa(edgePixels)

var ErrNoAvatar = errors.New("player has no discord avatar")

type Mirrored struct {
	Key   string
	Bytes int
	Width int
}

type Store struct {
	dir       string
	client    *http.Client
	userAgent string
}

func NewStore(dir, userAgent string) (*Store, error) {
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return nil, fmt.Errorf("create avatar cache: %w", err)
	}
	return &Store{dir: dir, client: &http.Client{Timeout: timeout}, userAgent: userAgent}, nil
}

func (s *Store) Ingest(ctx context.Context, discordUserID, avatarHash string) (Mirrored, error) {
	if discordUserID == "" || avatarHash == "" {
		return Mirrored{}, ErrNoAvatar
	}
	original, err := s.download(ctx, sourceURL(discordUserID, avatarHash))
	if err != nil {
		return Mirrored{}, err
	}
	square, err := media.Pipe(ctx, original,
		"-i", "pipe:0",
		"-vf", "scale="+edge+":"+edge+":force_original_aspect_ratio=increase,crop="+edge+":"+edge,
		"-frames:v", "1",
		"-f", "image2pipe",
		"-vcodec", "png",
		"pipe:1",
	)
	if err != nil {
		return Mirrored{}, fmt.Errorf("normalise avatar: %w", err)
	}
	key := checksum(square)
	if err := s.write(key, square); err != nil {
		return Mirrored{}, err
	}
	return Mirrored{Key: key, Bytes: len(square), Width: edgePixels}, nil
}

func (s *Store) Read(key string) ([]byte, error) {
	if !ValidKey(key) {
		return nil, ErrNoAvatar
	}
	return os.ReadFile(s.pathFor(key))
}

func (s *Store) write(key string, body []byte) error {
	target := s.pathFor(key)
	if _, err := os.Stat(target); err == nil {
		return nil
	}
	if err := os.WriteFile(target, body, fileMode); err != nil {
		return fmt.Errorf("write avatar: %w", err)
	}
	return nil
}

func (s *Store) pathFor(key string) string {
	return filepath.Join(s.dir, key+".png")
}

func (s *Store) download(ctx context.Context, from string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, from, nil)
	if err != nil {
		return nil, fmt.Errorf("build avatar request: %w", err)
	}
	request.Header.Set("User-Agent", s.userAgent)

	response, err := s.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("fetch avatar: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("avatar source returned %s", response.Status)
	}
	return io.ReadAll(io.LimitReader(response.Body, fetchLimit))
}

func sourceURL(discordUserID, avatarHash string) string {
	return "https://cdn.discordapp.com/avatars/" + discordUserID + "/" + avatarHash + ".png?size=" + edge
}

func checksum(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func ValidKey(key string) bool {
	if len(key) != keyLength {
		return false
	}
	return strings.TrimLeft(key, "0123456789abcdef") == ""
}
