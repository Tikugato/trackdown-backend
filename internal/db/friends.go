package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	RelationNone     = "none"
	RelationFriend   = "friend"
	RelationIncoming = "incoming"
	RelationOutgoing = "outgoing"

	searchLimit = 10
)

var ErrNoSuchPlayer = errors.New("no player with that id")

type Person struct {
	PlayerID       string    `json:"player_id"`
	Name           string    `json:"name"`
	Colour         string    `json:"colour,omitempty"`
	Avatar         string    `json:"avatar,omitempty"`
	FriendsCanJoin bool      `json:"-"`
	SeenAt         time.Time `json:"-"`
	Relation       string    `json:"relation,omitempty"`
}

type Circle struct {
	Friends  []Person
	Incoming []Person
	Outgoing []Person
}

func FriendIDs(ctx context.Context, q Queryer, playerID string) ([]string, error) {
	rows, err := q.Query(ctx, `
		SELECT CASE WHEN requester_id = $1 THEN addressee_id ELSE requester_id END
		FROM friendship
		WHERE status = 'accepted' AND $1 IN (requester_id, addressee_id)`, playerID)
	if err != nil {
		return nil, fmt.Errorf("friend ids: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func FriendCircle(ctx context.Context, q Queryer, playerID string) (Circle, error) {
	rows, err := q.Query(ctx, `
		SELECT f.requester_id = $1, f.status, p.id, p.display_name, coalesce(p.colour, ''), coalesce(a.checksum, ''), p.friends_can_join, p.last_seen_at
		FROM friendship f
		JOIN player p ON p.id = CASE WHEN f.requester_id = $1 THEN f.addressee_id ELSE f.requester_id END
		LEFT JOIN asset a ON a.id = p.avatar_asset_id
		WHERE $1 IN (f.requester_id, f.addressee_id)
		ORDER BY p.display_name`, playerID)
	if err != nil {
		return Circle{}, fmt.Errorf("friend circle: %w", err)
	}
	defer rows.Close()

	circle := Circle{Friends: []Person{}, Incoming: []Person{}, Outgoing: []Person{}}
	for rows.Next() {
		var sentByMe bool
		var status string
		var who Person
		if err := rows.Scan(&sentByMe, &status, &who.PlayerID, &who.Name, &who.Colour, &who.Avatar, &who.FriendsCanJoin, &who.SeenAt); err != nil {
			return Circle{}, fmt.Errorf("scan friend: %w", err)
		}
		switch {
		case status == "accepted":
			circle.Friends = append(circle.Friends, who)
		case sentByMe:
			circle.Outgoing = append(circle.Outgoing, who)
		default:
			circle.Incoming = append(circle.Incoming, who)
		}
	}
	return circle, rows.Err()
}

func relationExpr(target string) string {
	return `coalesce((
		           SELECT CASE WHEN f.status = 'accepted' THEN $2 WHEN f.requester_id = $1 THEN $3 ELSE $4 END
		           FROM friendship f
		           WHERE (f.requester_id = $1 AND f.addressee_id = ` + target + `) OR (f.requester_id = ` + target + ` AND f.addressee_id = $1)
		       ), $5)`
}

func RelationBetween(ctx context.Context, q Queryer, playerID, targetID string) (string, error) {
	var relation string
	err := q.QueryRow(ctx, `SELECT `+relationExpr("$6::uuid"),
		playerID, RelationFriend, RelationOutgoing, RelationIncoming, RelationNone, targetID).Scan(&relation)
	if err != nil {
		return "", fmt.Errorf("relation: %w", err)
	}
	return relation, nil
}

func SearchPlayers(ctx context.Context, q Queryer, playerID, search string) ([]Person, error) {
	rows, err := q.Query(ctx, `
		SELECT p.id, p.display_name, coalesce(p.colour, ''), coalesce(a.checksum, ''),
		       `+relationExpr("p.id")+`
		FROM player p
		LEFT JOIN asset a ON a.id = p.avatar_asset_id
		WHERE NOT p.is_guest AND p.id <> $1
		  AND (p.display_name ILIKE $6 OR p.discord_username ILIKE $6)
		ORDER BY p.display_name
		LIMIT $7`,
		playerID, RelationFriend, RelationOutgoing, RelationIncoming, RelationNone, LikePattern(search), searchLimit)
	if err != nil {
		return nil, fmt.Errorf("search players: %w", err)
	}
	found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Person, error) {
		var who Person
		err := row.Scan(&who.PlayerID, &who.Name, &who.Colour, &who.Avatar, &who.Relation)
		return who, err
	})
	if found == nil {
		found = []Person{}
	}
	return found, err
}

func RequestFriend(ctx context.Context, tx pgx.Tx, playerID, targetID string) (string, error) {
	var guest bool
	err := tx.QueryRow(ctx, `SELECT is_guest FROM player WHERE id = $1`, targetID).Scan(&guest)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && guest) {
		return "", ErrNoSuchPlayer
	}
	if err != nil {
		return "", fmt.Errorf("look up player: %w", err)
	}
	var requester, status string
	err = tx.QueryRow(ctx, `
		SELECT requester_id, status FROM friendship
		WHERE least(requester_id, addressee_id) = least($1::uuid, $2::uuid)
		  AND greatest(requester_id, addressee_id) = greatest($1::uuid, $2::uuid)
		FOR UPDATE`, playerID, targetID).Scan(&requester, &status)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return RelationOutgoing, insertRequest(ctx, tx, playerID, targetID)
	case err != nil:
		return "", fmt.Errorf("look up friendship: %w", err)
	case status == "accepted" || requester == playerID:
		return relationOf(status), nil
	default:
		return RelationFriend, acceptRequest(ctx, tx, targetID, playerID)
	}
}

func relationOf(status string) string {
	if status == "accepted" {
		return RelationFriend
	}
	return RelationOutgoing
}

func insertRequest(ctx context.Context, tx pgx.Tx, playerID, targetID string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO friendship (requester_id, addressee_id, status) VALUES ($1, $2, 'pending')`, playerID, targetID)
	if err != nil {
		return fmt.Errorf("send friend request: %w", err)
	}
	return nil
}

func acceptRequest(ctx context.Context, tx pgx.Tx, requesterID, addresseeID string) error {
	_, err := tx.Exec(ctx, `
		UPDATE friendship SET status = 'accepted', answered_at = now()
		WHERE requester_id = $1 AND addressee_id = $2`, requesterID, addresseeID)
	if err != nil {
		return fmt.Errorf("accept friend request: %w", err)
	}
	return nil
}

func RemoveFriend(ctx context.Context, q Queryer, playerID, targetID string) (bool, error) {
	tag, err := q.Exec(ctx, `
		DELETE FROM friendship
		WHERE least(requester_id, addressee_id) = least($1::uuid, $2::uuid)
		  AND greatest(requester_id, addressee_id) = greatest($1::uuid, $2::uuid)`, playerID, targetID)
	if err != nil {
		return false, fmt.Errorf("remove friend: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

func SetFriendsCanJoin(ctx context.Context, q Queryer, playerID string, allowed bool) error {
	_, err := q.Exec(ctx, `UPDATE player SET friends_can_join = $2 WHERE id = $1 AND NOT is_guest`, playerID, allowed)
	if err != nil {
		return fmt.Errorf("set friends_can_join: %w", err)
	}
	return nil
}

func MarkSeen(ctx context.Context, q Queryer, playerID string) error {
	_, err := q.Exec(ctx, `UPDATE player SET last_seen_at = now() WHERE id = $1`, playerID)
	if err != nil {
		return fmt.Errorf("mark seen: %w", err)
	}
	return nil
}
