package lobby

import (
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxTextRunes = 280
	chatFlushAt  = 200
)

func CleanText(text string) (string, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", ErrEmptyText
	}
	if utf8.RuneCountInString(trimmed) > maxTextRunes {
		return "", ErrTooLong
	}
	return trimmed, nil
}

func (l *Lobby) onChat(playerID, text string) error {
	if _, ok := l.players[playerID]; !ok {
		return ErrUnknownPlayer
	}
	if l.round != nil && l.status == StatusPlaying {
		return ErrMidRound
	}
	clean, err := CleanText(text)
	if err != nil {
		return err
	}
	l.chat = append(l.chat, ChatRecord{PlayerID: playerID, Text: clean, SentAt: time.Now()})
	l.emit(Said{PlayerID: playerID, Text: clean})
	if len(l.chat) >= chatFlushAt {
		l.flushChat()
	}
	return nil
}

func (l *Lobby) flushChat() {
	if len(l.chat) == 0 {
		return
	}
	l.sink.LobbyChat(LobbyChatRecord{LobbyID: l.id, Messages: l.chat})
	l.chat = nil
}
