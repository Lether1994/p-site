package auth

import (
	"strings"
	"testing"
	"time"
)

func TestHashPasswordRoundTrip(t *testing.T) {
	h, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "pbkdf2-sha256$") {
		t.Fatalf("unexpected encoding: %s", h)
	}
	if !VerifyPassword(h, "correct horse battery staple") {
		t.Fatal("right password rejected")
	}
	if VerifyPassword(h, "wrong") {
		t.Fatal("wrong password accepted")
	}
	if VerifyPassword("garbage", "x") || VerifyPassword("", "") {
		t.Fatal("malformed hash accepted")
	}
}

func TestSessions(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := &Sessions{Secret: []byte("0123456789abcdef0123456789abcdef"), TTL: time.Hour, Now: func() time.Time { return now }}
	tok, err := s.Issue()
	if err != nil {
		t.Fatal(err)
	}
	if !s.Verify(tok) {
		t.Fatal("fresh token rejected")
	}
	if s.Verify(tok+"x") || s.Verify("v1.1.x.y") || s.Verify("") {
		t.Fatal("tampered token accepted")
	}
	now = now.Add(2 * time.Hour)
	if s.Verify(tok) {
		t.Fatal("expired token accepted")
	}
	other := &Sessions{Secret: []byte("ffffffffffffffffffffffffffffffff")}
	if other.Verify(tok) {
		t.Fatal("token accepted with wrong secret")
	}
}

func TestLimiter(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	l := NewLimiter(3, time.Minute, 10*time.Minute)
	l.Now = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		if !l.Allow("1.2.3.4") {
			t.Fatalf("blocked too early at %d", i)
		}
		l.Fail("1.2.3.4")
	}
	if l.Allow("1.2.3.4") {
		t.Fatal("not blocked after max failures")
	}
	if !l.Allow("5.6.7.8") {
		t.Fatal("block leaked to another key")
	}
	now = now.Add(11 * time.Minute)
	if !l.Allow("1.2.3.4") {
		t.Fatal("still blocked after block window")
	}
	l.Fail("1.2.3.4")
	l.Reset("1.2.3.4")
	if l.state["1.2.3.4"] != nil {
		t.Fatal("Reset did not clear")
	}
}

func TestSessionsEpochRevocation(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := &Sessions{Secret: []byte("0123456789abcdef0123456789abcdef"), TTL: time.Hour, Now: func() time.Time { return now }}
	tok, err := s.Issue()
	if err != nil {
		t.Fatal(err)
	}
	if !s.Verify(tok) {
		t.Fatal("fresh token rejected")
	}
	s.SetEpoch(1)
	if s.Verify(tok) {
		t.Fatal("token from old epoch accepted")
	}
	tok2, err := s.Issue()
	if err != nil {
		t.Fatal(err)
	}
	if !s.Verify(tok2) {
		t.Fatal("token from new epoch rejected")
	}
}
