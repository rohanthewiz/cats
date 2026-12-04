package wire

import (
	"encoding/json"
	"testing"
)

// The session reply must keep the fields catway sent before LoginReply existed
// (a map of session and expires_at; only the key order differs, which no JSON
// parser reads), because every installed phone app parses it. A grant reply
// carries no session field: only a client that asked for a grant gets one,
// and it reads Credential.
func TestLoginReplyShapes(t *testing.T) {
	for _, c := range []struct {
		name  string
		reply LoginReply
		want  string
	}{
		{"session", LoginReply{Session: "123.abc", ExpiresAt: 123}, `{"session":"123.abc","expires_at":123}`},
		{"grant", LoginReply{Credential: "catsdev_x", GrantID: "ab12cd34"}, `{"credential":"catsdev_x","grant_id":"ab12cd34"}`},
		{"refused", LoginReply{Error: "invalid password or pairing token"}, `{"error":"invalid password or pairing token"}`},
	} {
		b, err := json.Marshal(c.reply)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != c.want {
			t.Errorf("%s: %s, want %s", c.name, b, c.want)
		}
	}
}

// Bearer prefers the grant, falls back to the session, and Durable tells the
// two apart, whichever catway (old or new) wrote the reply.
func TestLoginReplyBearer(t *testing.T) {
	var old LoginReply
	if err := json.Unmarshal([]byte(`{"session":"123.abc","expires_at":123}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.Bearer() != "123.abc" || old.Durable() {
		t.Errorf("session reply: Bearer %q, Durable %v", old.Bearer(), old.Durable())
	}
	grant := LoginReply{Credential: "catsdev_x", GrantID: "ab12cd34"}
	if grant.Bearer() != "catsdev_x" || !grant.Durable() {
		t.Errorf("grant reply: Bearer %q, Durable %v", grant.Bearer(), grant.Durable())
	}
}
