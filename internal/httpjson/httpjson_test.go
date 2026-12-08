package httpjson

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAPIError(t *testing.T) {
	for _, c := range []struct{ body, msg, raw string }{
		{`{"detail":"bad criteria"}`, "bad criteria", ""},
		{`{"detail":{"field":"x"}}`, `{"field":"x"}`, ""},
		{`{"error":{"message":"no key"}}`, "no key", ""},
		{`{"error":"quota"}`, "quota", ""},
		{`{"message":"slow down"}`, "slow down", ""},
		{`<html>oops</html>`, "", "<html>oops</html>"},
	} {
		e := apiError("p", 400, []byte(c.body))
		if e.Message != c.msg || e.Body != c.raw {
			t.Errorf("%s: %+v", c.body, e)
		}
	}
	if e := apiError("p", 503, nil); e.Error() != "p: HTTP 503: Service Unavailable" || !e.Temporary() {
		t.Errorf("%v", e)
	}
	long := strings.Repeat("é", 400)
	if s := shorten(long, 501); !strings.HasSuffix(s, "…") || len(s) > 504 || !strings.HasPrefix(long, strings.TrimSuffix(s, "…")) {
		t.Errorf("shorten broke a character: %q", s[len(s)-8:])
	}
}

func TestRetryAfter(t *testing.T) {
	if retryAfter("3") != 3*time.Second || retryAfter("") != 0 || retryAfter("soon") != 0 {
		t.Error("seconds")
	}
	if d := retryAfter(time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)); d < 59*time.Minute {
		t.Errorf("date: %v", d)
	}
}

func TestText(t *testing.T) {
	if Text("a") != "a" || Text(1.5) != "1.5" || Text(nil) != "null" || Text([]any{"x"}) != `["x"]` {
		t.Error("Text")
	}
}
