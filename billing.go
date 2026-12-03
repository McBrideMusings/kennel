package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// nextBilling is the next moment after now that the account a profile logs a
// tool into starts a new billing month, and the file and value it came from.
// hack: assumes monthly billing anchored on the day the read date names; an
// annual plan or an anchor the provider moved reads wrong. Upgrade when either
// harness writes its renewal date.
func nextBilling(cfg *Config, tool, profile string, now time.Time) (time.Time, string, error) {
	dir, defaultHome := profileHome(cfg, profile, tool)
	var file, raw string
	var err error
	switch tool {
	case "claude":
		file = claudeJSON(dir, defaultHome)
		raw, err = claudeSubscriptionStart(file)
	case "codex":
		file = filepath.Join(dir, "auth.json")
		raw, err = codexActiveUntil(file)
	default:
		return time.Time{}, "", fmt.Errorf("%s keeps no billing date kennel can read (billing works for claude and codex); name the tools to route", tool)
	}
	if err != nil {
		return time.Time{}, "", err
	}
	anchor, perr := time.Parse(time.RFC3339Nano, raw)
	if perr != nil {
		return time.Time{}, "", fmt.Errorf("%s: %q is not a time: %v", tilde(file), raw, perr)
	}
	next := nextMonthly(anchor.UTC(), now)
	logf("billing: %s profile %s read %s = %s, next %s (monthly)", tool, profileName(profile), tilde(file), raw, next.Format(time.RFC3339))
	return next, tilde(file), nil
}

func profileName(p string) string {
	if p == "" {
		return "(no route)"
	}
	return p
}

func claudeSubscriptionStart(file string) (string, error) {
	var c struct {
		OAuthAccount struct {
			SubscriptionCreatedAt string `json:"subscriptionCreatedAt"`
		} `json:"oauthAccount"`
	}
	ok, err := readJSON(file, &c)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("%s does not exist: log in to Claude in that home first", tilde(file))
	}
	if c.OAuthAccount.SubscriptionCreatedAt == "" {
		return "", fmt.Errorf("%s has no oauthAccount.subscriptionCreatedAt: not a subscription login", tilde(file))
	}
	return c.OAuthAccount.SubscriptionCreatedAt, nil
}

// codexActiveUntil reads the subscription end claim from the id_token Codex
// stores after a ChatGPT login. The token's signature is not checked: kennel
// only reads a date the user's own login wrote.
func codexActiveUntil(file string) (string, error) {
	var a struct {
		Tokens struct {
			IDToken string `json:"id_token"`
		} `json:"tokens"`
	}
	ok, err := readJSON(file, &a)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("%s does not exist: log in to Codex in that home first", tilde(file))
	}
	parts := strings.Split(a.Tokens.IDToken, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("%s: tokens.id_token is not a JWT: not a ChatGPT login", tilde(file))
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return "", fmt.Errorf("%s: id_token payload: %v", tilde(file), err)
	}
	var claims struct {
		Auth struct {
			ActiveUntil string `json:"chatgpt_subscription_active_until"`
		} `json:"https://api.openai.com/auth"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", fmt.Errorf("%s: id_token payload: %v", tilde(file), err)
	}
	if claims.Auth.ActiveUntil == "" {
		return "", fmt.Errorf("%s: id_token has no chatgpt_subscription_active_until: not a paid ChatGPT login", tilde(file))
	}
	return claims.Auth.ActiveUntil, nil
}

// nextMonthly is the first monthly anniversary of anchor after now, the day
// held to the month's last day when the month is shorter (Jan 31 → Feb 28).
func nextMonthly(anchor, now time.Time) time.Time {
	for k := 0; ; k++ {
		first := time.Date(anchor.Year(), anchor.Month()+time.Month(k), 1, anchor.Hour(), anchor.Minute(), anchor.Second(), anchor.Nanosecond(), anchor.Location())
		last := first.AddDate(0, 1, -1).Day()
		t := first.AddDate(0, 0, min(anchor.Day(), last)-1)
		if t.After(now) {
			return t
		}
	}
}
