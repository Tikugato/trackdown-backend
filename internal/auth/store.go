package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tikugato/trackdown-backend/internal/avatars"
	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/lobby"
)

const maxUserAgent = 512

type store struct {
	pool db.Queryer
}

type stored struct {
	player     lobby.Player
	avatarHash string
	mirrored   bool
}

func (s *store) upsertMember(ctx context.Context, who discordUser) (stored, error) {
	var found stored
	var colour, hash, assetID *string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO player (id, display_name, discord_user_id, discord_username, is_guest, last_seen_at)
		VALUES ($1, $2, $3, $4, false, now())
		ON CONFLICT (discord_user_id) DO UPDATE SET
			display_name = EXCLUDED.display_name,
			discord_username = EXCLUDED.discord_username,
			last_seen_at = now()
		RETURNING id, display_name, colour, is_guest, friends_can_join, discord_avatar_hash, avatar_asset_id`,
		db.NewID(), who.displayName(), who.ID, who.Username).
		Scan(&found.player.ID, &found.player.Name, &colour, &found.player.IsGuest, &found.player.FriendsCanJoin, &hash, &assetID)
	if err != nil {
		return stored{}, fmt.Errorf("upsert discord player: %w", err)
	}
	if colour != nil {
		found.player.Colour = *colour
	}
	if hash != nil {
		found.avatarHash = *hash
	}
	found.mirrored = assetID != nil
	return found, nil
}

func (s *store) linkAvatar(ctx context.Context, playerID, avatarHash string, mirrored avatars.Mirrored) (string, error) {
	var assetID string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO asset (id, kind, cdn_path, checksum, mime_type, byte_size, width, height, mirrored_at)
		VALUES ($1, 'avatar', $2, $3, $4, $5, $6, $6, now())
		ON CONFLICT (checksum) DO UPDATE SET mirrored_at = now()
		RETURNING id`,
		db.NewID(), mirrored.Key, mirrored.Key, avatars.ContentType, mirrored.Bytes, mirrored.Width).
		Scan(&assetID)
	if err != nil {
		return "", fmt.Errorf("store avatar asset: %w", err)
	}
	_, err = s.pool.Exec(ctx, `
		UPDATE player SET discord_avatar_hash = $1, avatar_asset_id = $2 WHERE id = $3`,
		avatarHash, assetID, playerID)
	if err != nil {
		return "", fmt.Errorf("link avatar to player: %w", err)
	}
	return mirrored.Key, nil
}

func (s *store) openSession(ctx context.Context, playerID, tokenHash, agent string, expires time.Time) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO player_session (id, player_id, token_hash, user_agent, expires_at)
		VALUES ($1, $2, $3, $4, $5)`,
		db.NewID(), playerID, tokenHash, clip(agent, maxUserAgent), expires)
	if err != nil {
		return fmt.Errorf("open player session: %w", err)
	}
	return nil
}

func (s *store) bySession(ctx context.Context, tokenHash string) (lobby.Player, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT p.id, p.display_name, p.colour, p.is_guest, p.friends_can_join, a.checksum
		FROM player_session s
		JOIN player p ON p.id = s.player_id
		LEFT JOIN asset a ON a.id = p.avatar_asset_id
		WHERE s.token_hash = $1 AND s.expires_at > now() AND NOT p.is_guest`, tokenHash)
	player, err := scanPlayer(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return lobby.Player{}, ErrNoSession
	}
	if err != nil {
		return lobby.Player{}, fmt.Errorf("look up player session: %w", err)
	}
	return player, nil
}

func (s *store) closeSession(ctx context.Context, tokenHash string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM player_session WHERE token_hash = $1`, tokenHash)
	if err != nil {
		return fmt.Errorf("close player session: %w", err)
	}
	return nil
}

func scanPlayer(row pgx.Row) (lobby.Player, error) {
	var player lobby.Player
	var colour, avatar *string
	if err := row.Scan(&player.ID, &player.Name, &colour, &player.IsGuest, &player.FriendsCanJoin, &avatar); err != nil {
		return lobby.Player{}, err
	}
	if colour != nil {
		player.Colour = *colour
	}
	if avatar != nil {
		player.Avatar = *avatar
	}
	return player, nil
}

func clip(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit]
}

func (s *store) avatarKey(ctx context.Context, playerID string) string {
	var key *string
	err := s.pool.QueryRow(ctx, `
		SELECT a.checksum FROM player p
		LEFT JOIN asset a ON a.id = p.avatar_asset_id
		WHERE p.id = $1`, playerID).Scan(&key)
	if err != nil || key == nil {
		return ""
	}
	return *key
}
