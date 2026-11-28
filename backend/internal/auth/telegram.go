package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	telegramAuthMaxAge          = 24 * time.Hour
	telegramAuthFutureTolerance = 5 * time.Minute
)

// TelegramUser represents verified Telegram user info.
type TelegramUser struct {
	ID        int64
	FirstName string
	Username  string
}

// VerifyTelegramAuth checks the hash from Telegram Login Widget.
func VerifyTelegramAuth(botToken string, data map[string]string, hash string) (*TelegramUser, error) {
	if botToken == "" {
		return nil, fmt.Errorf("telegram bot token not configured")
	}

	// Build data_check_string from sorted keys, excluding hash.
	var keys []string
	for k := range data {
		if k == "hash" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var pairs []string
	for _, k := range keys {
		pairs = append(pairs, fmt.Sprintf("%s=%s", k, data[k]))
	}
	dataCheckString := strings.Join(pairs, "\n")

	// Login Widget uses SHA256(bot_token) as the HMAC secret.
	secretKey := sha256.Sum256([]byte(botToken))
	h := hmac.New(sha256.New, secretKey[:])
	h.Write([]byte(dataCheckString))
	expectedHash := hex.EncodeToString(h.Sum(nil))

	if !hmac.Equal([]byte(expectedHash), []byte(hash)) {
		return nil, fmt.Errorf("invalid telegram hash")
	}

	authDate, err := strconv.ParseInt(data["auth_date"], 10, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid telegram auth_date: %w", err)
	}
	now := time.Now()
	authTime := time.Unix(authDate, 0)
	if authTime.After(now.Add(telegramAuthFutureTolerance)) {
		return nil, fmt.Errorf("telegram auth_date is in the future")
	}
	if now.Sub(authTime) > telegramAuthMaxAge {
		return nil, fmt.Errorf("telegram auth_date expired")
	}

	id, err := strconv.ParseInt(data["id"], 10, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid telegram id: %w", err)
	}

	return &TelegramUser{
		ID:        id,
		FirstName: data["first_name"],
		Username:  data["username"],
	}, nil
}
