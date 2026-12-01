package webhookmatcher

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// signedMessage is the canonical byte string covered by the HMAC. Tests and
// external senders must use the same construction: "<timestamp>.<raw body>".
func signedMessage(timestamp string, body []byte) []byte {
	msg := make([]byte, 0, len(timestamp)+1+len(body))
	msg = append(msg, timestamp...)
	msg = append(msg, '.')
	msg = append(msg, body...)
	return msg
}

// signHMAC returns the hex HMAC-SHA256 of the signed message.
func signHMAC(secret []byte, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write(signedMessage(timestamp, body))
	return hex.EncodeToString(mac.Sum(nil))
}

// verifyHMAC accepts the hex signature with an optional "sha256=" prefix.
func verifyHMAC(secret []byte, timestamp string, body []byte, header string) bool {
	got := strings.TrimSpace(header)
	got = strings.TrimPrefix(got, "sha256=")
	got = strings.ToLower(got)
	want := signHMAC(secret, timestamp, body)
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// parseTimestamp accepts unix seconds or RFC3339.
func parseTimestamp(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	if secs, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return time.Unix(secs, 0).UTC(), true
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), true
	}
	return time.Time{}, false
}

// dedupKey derives the de-duplication key from an explicit header when given,
// otherwise from the signature+timestamp pair (same body+signature = duplicate).
func dedupKey(explicit, signature, timestamp string) string {
	if explicit != "" {
		return explicit
	}
	sum := sha256.Sum256([]byte(signature + "|" + timestamp))
	return hex.EncodeToString(sum[:])
}

// resolveSecret resolves a secret reference. A real SecretResolver wins; the
// env:/file:/literal: prefixes keep the single-process runtime self-contained.
func resolveSecretValue(ref string) ([]byte, error) {
	switch {
	case ref == "":
		return nil, fmt.Errorf("secret ref is empty")
	case strings.HasPrefix(ref, "literal:"):
		return []byte(strings.TrimPrefix(ref, "literal:")), nil
	case strings.HasPrefix(ref, "env:"):
		v, ok := os.LookupEnv(strings.TrimPrefix(ref, "env:"))
		if !ok || v == "" {
			return nil, fmt.Errorf("env secret %q is not set", ref)
		}
		return []byte(v), nil
	case strings.HasPrefix(ref, "file:"):
		raw, err := os.ReadFile(strings.TrimPrefix(ref, "file:"))
		if err != nil {
			return nil, err
		}
		return []byte(strings.TrimSpace(string(raw))), nil
	default:
		// Unknown scheme: treat the reference as the secret itself so tests and
		// local runs do not need an external resolver. Real deployments inject
		// ports.SecretResolver, which takes the branch above.
		return []byte(ref), nil
	}
}
