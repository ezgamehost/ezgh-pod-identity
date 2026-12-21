package agent

import (
	"encoding/base64"
	"net/http/httptest"
	"strings"
	"testing"
)

const guestUID = "c32e59fd-685f-4621-b791-c36aaa81709c"

func projected(uid string) string {
	payload := `{"aud":["pods.kubernetes.ezghcloud.com"],"kubernetes.io":{"pod":{"uid":"` + uid + `"}}}`
	return "e30." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".c2ln"
}

func TestGuestBinding(t *testing.T) {
	for _, tc := range []struct{ ip, uid string }{
		{"", ""}, {"", guestUID}, {"10.40.0.3", ""}, {"10.40.0.3", "web"},
		{"::ffff:10.40.0.3", guestUID}, {"fd00::2", guestUID}, {"127.0.0.1", guestUID},
		{"169.254.170.23", guestUID}, {"0.0.0.0", guestUID},
	} {
		a := &Agent{}
		if err := a.BindGuest(tc.ip, tc.uid); err == nil {
			t.Errorf("accepted %q %q", tc.ip, tc.uid)
		}
	}
}

func TestGuestOnlyExchangesItsOwnProjectedToken(t *testing.T) {
	a, api := newAgent(t, func(n int) (int, string, string) {
		if n == 1 {
			return 200, "", okBody
		}
		return 401, "", "refused"
	})
	if err := a.BindGuest("10.40.0.3", guestUID); err != nil {
		t.Fatal(err)
	}
	const src = "10.40.0.3:1234"
	const host = "169.254.170.23"
	good := projected(guestUID)
	for _, tc := range []struct {
		addr, host, auth string
		want             int
	}{
		{"10.40.0.4:2222", host, good, 403},
		{"127.0.0.1:1234", host, good, 403},
		{"bad", host, good, 403},
		{src, "other.example", good, 403},
		{src, host, "not-a-projected-token", 401},
		{src, host, "a.%!@.c", 401},
		{src, host, "a.e30.c", 401},
		{src, host, projected("00000000-0000-0000-0000-000000000000"), 401},
		{src, host, good + ".extra", 401},
		{src, host, "Bearer " + good, 200},
		{src, host + ":80", good, 401},
	} {
		r := httptest.NewRequest("GET", "http://"+tc.host+CredentialsPath, nil)
		r.RemoteAddr = tc.addr
		r.Header.Set("X-Forwarded-For", "10.40.0.3")
		r.Header.Set("Authorization", tc.auth)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != tc.want || strings.Contains(w.Body.String(), tc.auth) ||
			(w.Code != 200 && strings.Contains(w.Body.String(), "apiKey")) {
			t.Errorf("guest %s to %s: got %d, want %d", tc.addr, tc.host, w.Code, tc.want)
		}
	}
	if len(api.exchanges) != 2 || api.exchanges[0] != good || api.exchanges[1] != good {
		t.Errorf("expected two live exchanges, got %d", len(api.exchanges))
	}
}
