package nodes

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

type fakeNodeScanner struct {
	values []any
	err    error
}

func (s fakeNodeScanner) Scan(dest ...any) error {
	if s.err != nil {
		return s.err
	}
	if len(dest) != len(s.values) {
		return errors.New("unexpected scan destination count")
	}
	for i, value := range s.values {
		target := reflect.ValueOf(dest[i]).Elem()
		if value == nil {
			target.SetZero()
			continue
		}
		source := reflect.ValueOf(value)
		if !source.Type().AssignableTo(target.Type()) {
			return errors.New("unexpected scan value type")
		}
		target.Set(source)
	}
	return nil
}

func TestScanNodeRowConfigSyncFields(t *testing.T) {
	publicIP := "192.0.2.1"
	dest := "www.microsoft.com"
	privateKey := "private"
	publicKey := "public"
	decoyHost := "decoy-site"
	configError := "xray test failed"
	lastSeen := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	createdAt := lastSeen.Add(-time.Hour)
	updatedAt := lastSeen.Add(time.Hour)
	row := fakeNodeScanner{values: []any{
		"node-1", "node", "node.example.com", "DE", &publicIP, StatusOnline,
		"token-hash", "api-token", &dest, &privateKey, &publicKey,
		[]string{"short-id"}, &decoyHost,
		int64(7), "desired-hash", int64(6), "applied-hash", &configError,
		&lastSeen, createdAt, updatedAt,
	}}

	node, err := (&Repository{}).scanNodeRow(row)
	if err != nil {
		t.Fatalf("scan node: %v", err)
	}
	if node.ID != "node-1" || node.PublicIP == nil || *node.PublicIP != publicIP {
		t.Fatalf("basic node fields were not scanned: %+v", node)
	}
	if node.DesiredRevision != 7 || node.DesiredHash != "desired-hash" ||
		node.AppliedRevision != 6 || node.AppliedHash != "applied-hash" {
		t.Fatalf("config sync fields were not scanned: %+v", node)
	}
	if node.LastConfigError == nil || *node.LastConfigError != configError {
		t.Fatalf("last config error = %v, want %q", node.LastConfigError, configError)
	}
}

func TestScanNodeRowPropagatesErrors(t *testing.T) {
	want := errors.New("scan failed")
	if _, err := (&Repository{}).scanNodeRow(fakeNodeScanner{err: want}); !errors.Is(err, want) {
		t.Fatalf("scan error = %v, want %v", err, want)
	}
}

func TestTruncateConfigError(t *testing.T) {
	input := strings.Repeat("界", 4097)
	got := truncateConfigError(input)
	if utf8.RuneCountInString(got) != 4096 {
		t.Fatalf("truncated error length = %d runes, want 4096", utf8.RuneCountInString(got))
	}
	if !utf8.ValidString(got) {
		t.Fatal("truncated error is not valid UTF-8")
	}
	short := "unchanged"
	if got := truncateConfigError(short); got != short {
		t.Fatalf("short error = %q, want %q", got, short)
	}
}
