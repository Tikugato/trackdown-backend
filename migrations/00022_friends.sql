-- +goose Up
ALTER TABLE player ADD COLUMN friends_can_join boolean NOT NULL DEFAULT false;

CREATE TABLE friendship (
    requester_id uuid NOT NULL,
    requester_is_guest boolean NOT NULL DEFAULT false CHECK (NOT requester_is_guest),
    addressee_id uuid NOT NULL,
    addressee_is_guest boolean NOT NULL DEFAULT false CHECK (NOT addressee_is_guest),
    status text NOT NULL CHECK (status IN ('pending', 'accepted')),
    created_at timestamptz NOT NULL DEFAULT now(),
    answered_at timestamptz,
    PRIMARY KEY (requester_id, addressee_id),
    FOREIGN KEY (requester_id, requester_is_guest) REFERENCES player (id, is_guest) ON UPDATE CASCADE ON DELETE CASCADE,
    FOREIGN KEY (addressee_id, addressee_is_guest) REFERENCES player (id, is_guest) ON UPDATE CASCADE ON DELETE CASCADE,
    CHECK (requester_id <> addressee_id),
    CHECK ((status = 'accepted') = (answered_at IS NOT NULL))
);

CREATE UNIQUE INDEX friendship_pair_key ON friendship (least(requester_id, addressee_id), greatest(requester_id, addressee_id));
CREATE INDEX friendship_addressee_idx ON friendship (addressee_id);

-- +goose Down
DROP TABLE friendship;
ALTER TABLE player DROP COLUMN friends_can_join;
