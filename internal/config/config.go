package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	DatabaseURL string
	ListenAddr  string
	Environment string
	LogLevel    string
}

func Load() (Config, error) {
	cfg := Config{
		DatabaseURL: os.Getenv("DATABASE_URL"),
		ListenAddr:  fallback(os.Getenv("LISTEN_ADDR"), ":8080"),
		Environment: fallback(os.Getenv("ENVIRONMENT"), "development"),
		LogLevel:    fallback(os.Getenv("LOG_LEVEL"), "info"),
	}
	if problems := cfg.problems(); len(problems) > 0 {
		return Config{}, fmt.Errorf("invalid configuration: %s", strings.Join(problems, "; "))
	}
	return cfg, nil
}

func (c Config) problems() []string {
	var problems []string
	if c.DatabaseURL == "" {
		problems = append(problems, "DATABASE_URL is required")
	} else if _, err := url.Parse(c.DatabaseURL); err != nil {
		problems = append(problems, "DATABASE_URL is not a valid URL")
	}
	if err := validateAddr(c.ListenAddr); err != nil {
		problems = append(problems, err.Error())
	}
	if !isOneOf(c.Environment, "development", "production") {
		problems = append(problems, "ENVIRONMENT must be development or production")
	}
	if !isOneOf(c.LogLevel, "debug", "info", "warn", "error") {
		problems = append(problems, "LOG_LEVEL must be debug, info, warn or error")
	}
	return problems
}

func validateAddr(addr string) error {
	host, port, found := strings.Cut(addr, ":")
	if !found {
		return fmt.Errorf("LISTEN_ADDR must include a port, got %q", addr)
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return fmt.Errorf("LISTEN_ADDR port must be between 1 and 65535, got %q", port)
	}
	if strings.Contains(host, "/") {
		return fmt.Errorf("LISTEN_ADDR must be host:port, got %q", addr)
	}
	return nil
}

func isOneOf(value string, allowed ...string) bool {
	for _, candidate := range allowed {
		if value == candidate {
			return true
		}
	}
	return false
}

func fallback(value, def string) string {
	if value == "" {
		return def
	}
	return value
}
