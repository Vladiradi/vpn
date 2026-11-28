package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testTelegramBotToken = "123456:telegram-test-token"

func TestVerifyTelegramAuthValid(t *testing.T) {
	data := telegramAuthData(time.Now())
	hash := signTelegramAuthData(testTelegramBotToken, data)

	user, err := VerifyTelegramAuth(testTelegramBotToken, data, hash)
	if err != nil {
		t.Fatalf("VerifyTelegramAuth failed: %v", err)
	}
	if user.ID != 123456789 {
		t.Errorf("unexpected telegram id: %d", user.ID)
	}
	if user.FirstName != "Alice" {
		t.Errorf("unexpected first name: %q", user.FirstName)
	}
	if user.Username != "alice" {
		t.Errorf("unexpected username: %q", user.Username)
	}
}

func TestVerifyTelegramAuthTampered(t *testing.T) {
	data := telegramAuthData(time.Now())
	hash := signTelegramAuthData(testTelegramBotToken, data)
	data["first_name"] = "Mallory"

	if _, err := VerifyTelegramAuth(testTelegramBotToken, data, hash); err == nil {
		t.Fatal("expected tampered telegram data to be rejected")
	}
}

func TestVerifyTelegramAuthExpired(t *testing.T) {
	data := telegramAuthData(time.Now().Add(-telegramAuthMaxAge - time.Minute))
	hash := signTelegramAuthData(testTelegramBotToken, data)

	if _, err := VerifyTelegramAuth(testTelegramBotToken, data, hash); err == nil {
		t.Fatal("expected expired telegram data to be rejected")
	}
}

func TestVerifyTelegramAuthFuture(t *testing.T) {
	data := telegramAuthData(time.Now().Add(telegramAuthFutureTolerance + time.Minute))
	hash := signTelegramAuthData(testTelegramBotToken, data)

	if _, err := VerifyTelegramAuth(testTelegramBotToken, data, hash); err == nil {
		t.Fatal("expected future telegram data to be rejected")
	}
}

func TestTelegramPlaceholderEmail(t *testing.T) {
	const telegramID = int64(123456789)
	const want = "telegram_123456789@telegram.invalid"

	if got := telegramPlaceholderEmail(telegramID); got != want {
		t.Fatalf("unexpected placeholder email: got %q, want %q", got, want)
	}
	if got, again := telegramPlaceholderEmail(telegramID), telegramPlaceholderEmail(telegramID); got != again {
		t.Fatalf("placeholder email is not deterministic: %q != %q", got, again)
	}
}

func telegramAuthData(authDate time.Time) map[string]string {
	return map[string]string{
		"id":         "123456789",
		"first_name": "Alice",
		"username":   "alice",
		"auth_date":  strconv.FormatInt(authDate.Unix(), 10),
	}
}

func signTelegramAuthData(botToken string, data map[string]string) string {
	keys := make([]string, 0, len(data))
	for key := range data {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	pairs := make([]string, 0, len(keys))
	for _, key := range keys {
		pairs = append(pairs, key+"="+data[key])
	}

	secretKey := sha256.Sum256([]byte(botToken))
	h := hmac.New(sha256.New, secretKey[:])
	h.Write([]byte(strings.Join(pairs, "\n")))
	return hex.EncodeToString(h.Sum(nil))
}
