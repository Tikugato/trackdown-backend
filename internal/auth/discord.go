package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"golang.org/x/oauth2"
)

const (
	discordAuthorizeURL = "https://discord.com/oauth2/authorize"
	discordTokenURL     = "https://discord.com/api/oauth2/token"
	discordUserURL      = "https://discord.com/api/users/@me"
	maxUserBody         = 16 << 10
)

type discordUser struct {
	ID         string `json:"id"`
	Username   string `json:"username"`
	GlobalName string `json:"global_name"`
	Avatar     string `json:"avatar"`
}

func (u discordUser) displayName() string {
	if u.GlobalName != "" {
		return u.GlobalName
	}
	return u.Username
}

func discordOAuth(cfg Config) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		Scopes:       []string{"identify"},
		Endpoint: oauth2.Endpoint{
			AuthURL:   discordAuthorizeURL,
			TokenURL:  discordTokenURL,
			AuthStyle: oauth2.AuthStyleInParams,
		},
	}
}

func (a *Auth) authorizeURL(state, redirect string) string {
	return a.oauth.AuthCodeURL(state, oauth2.SetAuthURLParam("redirect_uri", redirect))
}

func (a *Auth) fetchUser(ctx context.Context, code, redirect string) (discordUser, error) {
	if code == "" {
		return discordUser{}, errors.New("discord sent no code")
	}
	token, err := a.oauth.Exchange(ctx, code, oauth2.SetAuthURLParam("redirect_uri", redirect))
	if err != nil {
		return discordUser{}, fmt.Errorf("exchange discord code: %w", err)
	}
	response, err := a.oauth.Client(ctx, token).Get(a.userURL)
	if err != nil {
		return discordUser{}, fmt.Errorf("fetch discord user: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return discordUser{}, fmt.Errorf("discord user request returned %d", response.StatusCode)
	}
	var who discordUser
	if err := json.NewDecoder(io.LimitReader(response.Body, maxUserBody)).Decode(&who); err != nil {
		return discordUser{}, fmt.Errorf("decode discord user: %w", err)
	}
	if who.ID == "" || who.displayName() == "" {
		return discordUser{}, errors.New("discord user is missing an id or a name")
	}
	return who, nil
}
