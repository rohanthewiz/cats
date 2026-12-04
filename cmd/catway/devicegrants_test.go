//go:build ghostty

package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/rohanthewiz/rweb"

	"github.com/rohanthewiz/cats/internal/ctlproto"
	"github.com/rohanthewiz/cats/internal/gwauth"
	"github.com/rohanthewiz/cats/internal/peergrant"
	"github.com/rohanthewiz/cats/internal/peersync"
	"github.com/rohanthewiz/cats/wire"
)

// login posts the login form the way a client does. asJSON is the native
// client's Accept header; device, when non-nil, adds the device field (its
// presence is the request for a grant, so a pointer to "" still asks).
func (f *grantorFixture) login(credential string, device *string, asJSON bool) rweb.Response {
	form := url.Values{wire.LoginFieldPassword: {credential}}
	if device != nil {
		form.Set(wire.LoginFieldDevice, *device)
	}
	h := []rweb.Header{{Key: "Content-Type", Value: "application/x-www-form-urlencoded"}}
	if asJSON {
		h = append(h, rweb.Header{Key: "Accept", Value: "application/json"})
	}
	return f.server.Request(http.MethodPost, wire.PathLogin, h, strings.NewReader(form.Encode()))
}

func (f *grantorFixture) unpair(bearer string) rweb.Response {
	h := []rweb.Header{{Key: "Authorization", Value: "Bearer " + bearer}}
	return f.server.Request(http.MethodPost, wire.PathDeviceUnpair, h, nil)
}

func loginReply(t *testing.T, resp rweb.Response) wire.LoginReply {
	t.Helper()
	if resp.Status() != http.StatusOK {
		t.Fatalf("login: %d %s", resp.Status(), resp.Body())
	}
	var reply wire.LoginReply
	if err := json.Unmarshal(resp.Body(), &reply); err != nil {
		t.Fatalf("login reply %q: %v", resp.Body(), err)
	}
	return reply
}

func ptr(s string) *string { return &s }

// The whole of N-082 in one flow: a phone redeems a labelled code for a device
// grant; the grant opens what a session opens; it still opens it after a
// "restart" (a fresh authenticator, hence a fresh signing key, over the same
// table); it is listed under the operator's label and the phone's own name;
// and revoking it from the desk closes the door.
func TestDeviceGrantLifecycle(t *testing.T) {
	f := newGrantor(t)
	info := f.mint(t, `{"label":"fold"}`)
	if info.Kind != "" {
		t.Fatalf("a device code came back as kind %q; old apps parse an empty kind", info.Kind)
	}

	reply := loginReply(t, f.login(info.Token, ptr("Pixel Fold 6"), true))
	if !reply.Durable() || reply.Session != "" || reply.ExpiresAt != 0 || reply.GrantID == "" {
		t.Fatalf("device login answered %+v, want a grant and no session", reply)
	}
	if !strings.HasPrefix(reply.Credential, peergrant.DevicePrefix) {
		t.Fatalf("credential %q is not a device grant", reply.Credential)
	}
	if replay := f.login(info.Token, ptr("Pixel Fold 6"), true); replay.Status() != http.StatusUnauthorized {
		t.Fatalf("replayed code: %d, want 401", replay.Status())
	}

	// Scope: everything a session opens. /ws is the reason the phone exists.
	for _, path := range []string{"/ws", "/"} {
		if r := f.get(path, reply.Credential); r.Status() != http.StatusOK {
			t.Fatalf("device grant on %s: %d %s", path, r.Status(), r.Body())
		}
	}

	// The restart: a new process signs with a new key, so every session is
	// dead, but the grant lives in the table and still gets the phone in.
	a2, err := gwauth.New("the-real-password", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	restarted := &authGuard{a: a2, grants: f.store}
	s2 := rweb.NewServer(rweb.ServerOptions{})
	s2.Use(restarted.middleware)
	s2.Get("/ws", func(ctx rweb.Context) error { return ctx.WriteText("terminals") })
	auth := []rweb.Header{{Key: "Authorization", Value: "Bearer " + reply.Credential}}
	if r := s2.Request(http.MethodGet, "/ws", auth, nil); r.Status() != http.StatusOK {
		t.Fatalf("device grant after a restart: %d, want 200", r.Status())
	}

	lr := &pairResponder{}
	f.o.handleDeviceGrants(lr)
	list, _ := lr.data.(ctlproto.DeviceGrantList)
	if len(list.Grants) != 1 || list.Grants[0].ID != reply.GrantID || list.Grants[0].Label != "fold" ||
		list.Grants[0].Device != "Pixel Fold 6" || list.Grants[0].LastUsed == 0 {
		t.Fatalf("device.grants = %+v (err %q)", list, lr.err)
	}
	// The peer verbs do not see, or reach, a device.
	pr := &pairResponder{}
	f.o.handlePeerGrants(pr)
	if pl, _ := pr.data.(ctlproto.PeerGrantList); len(pl.Grants) != 0 {
		t.Fatalf("peer.grants lists the phone: %+v", pl)
	}
	pr = &pairResponder{}
	f.o.handlePeerRevoke(json.RawMessage(`{"id":"`+reply.GrantID+`"}`), pr)
	if pr.err == "" {
		t.Fatal("revoke-peer-grant revoked a device grant")
	}

	rr := &pairResponder{}
	f.o.handleDeviceRevoke(json.RawMessage(`{"id":"`+reply.GrantID+`"}`), rr)
	if rr.err != "" {
		t.Fatalf("device.revoke: %s", rr.err)
	}
	if r := f.get("/ws", reply.Credential); r.Status() != http.StatusUnauthorized {
		t.Fatalf("revoked device grant on /ws: %d, want 401", r.Status())
	}
	rr = &pairResponder{}
	f.o.handleDeviceRevoke(json.RawMessage(`{"id":"`+reply.GrantID+`"}`), rr)
	if rr.err == "" {
		t.Fatal("revoking a revoked device grant succeeded")
	}
}

// Who gets a grant and who gets a session. Only a JSON client that sends the
// device field asks; an installed app that predates grants (no field) and a
// browser (cookie path, whatever it posts) keep getting sessions, and no grant
// is minted for either.
func TestDeviceGrantOnlyWhenAsked(t *testing.T) {
	f := newGrantor(t)

	// An old app: JSON, no device field. The reply is the session shape it
	// has always parsed.
	reply := loginReply(t, f.login(f.mint(t, "").Token, nil, true))
	if reply.Durable() || reply.Session == "" || reply.ExpiresAt == 0 {
		t.Fatalf("old-app login answered %+v, want a session", reply)
	}

	// A browser that somehow posts the field still gets a cookie session.
	resp := f.login(f.mint(t, "").Token, ptr("browser"), false)
	if resp.Status() != http.StatusSeeOther {
		t.Fatalf("browser login: %d, want a 303 into the app", resp.Status())
	}
	if n := len(f.store.List(peergrant.KindDevice)); n != 0 {
		t.Fatalf("%d device grant(s) minted for clients that did not ask", n)
	}

	// An empty name still asks: presence is the request.
	reply = loginReply(t, f.login(f.mint(t, "").Token, ptr(""), true))
	if !reply.Durable() {
		t.Fatalf("device field with an empty name answered %+v, want a grant", reply)
	}

	// The password asks too, and does not spend anybody's outstanding code.
	pending := f.mint(t, "")
	reply = loginReply(t, f.login("the-real-password", ptr("tablet"), true))
	if !reply.Durable() {
		t.Fatalf("password device login answered %+v, want a grant", reply)
	}
	if got := loginReply(t, f.login(pending.Token, ptr("phone"), true)); !got.Durable() {
		t.Fatal("a password login consumed the outstanding code")
	}

	// A refusal is a JSON 401, as it always was.
	bad := f.login("wrong", ptr("phone"), true)
	if bad.Status() != http.StatusUnauthorized {
		t.Fatalf("wrong credential: %d, want 401", bad.Status())
	}
	var refused wire.LoginReply
	if err := json.Unmarshal(bad.Body(), &refused); err != nil || refused.Error == "" || refused.Bearer() != "" {
		t.Fatalf("refusal body %q (%v)", bad.Body(), err)
	}
}

// Without a grant table the phone still gets in, on a session, rather than
// losing the code it just spent; the reply's shape says which it got.
func TestDeviceLoginWithoutStore(t *testing.T) {
	f := newGrantor(t)
	f.guard.grants = nil
	reply := loginReply(t, f.login(f.mint(t, "").Token, ptr("phone"), true))
	if reply.Durable() || reply.Session == "" {
		t.Fatalf("login without a grant table answered %+v, want a session", reply)
	}
	if r := f.unpair(reply.Session); r.Status() != http.StatusServiceUnavailable {
		t.Fatalf("unpair without a grant table: %d, want 503", r.Status())
	}
}

// Forget on the phone revokes the grant it presents, and only that one; a
// request authenticated any other way has nothing to revoke (400), and an
// unauthenticated one never reaches the handler.
func TestDeviceUnpair(t *testing.T) {
	f := newGrantor(t)
	keep := loginReply(t, f.login(f.mint(t, "").Token, ptr("tablet"), true))
	gone := loginReply(t, f.login(f.mint(t, "").Token, ptr("phone"), true))

	r := f.unpair(gone.Credential)
	if r.Status() != http.StatusOK {
		t.Fatalf("unpair: %d %s", r.Status(), r.Body())
	}
	var out wire.DeviceUnpairReply
	if err := json.Unmarshal(r.Body(), &out); err != nil || out.GrantID != gone.GrantID {
		t.Fatalf("unpair answered %q (%v), want grant %s", r.Body(), err, gone.GrantID)
	}
	if r := f.get("/ws", gone.Credential); r.Status() != http.StatusUnauthorized {
		t.Fatalf("unpaired grant on /ws: %d, want 401", r.Status())
	}
	// The guard no longer knows the credential, so the request never reaches
	// the handler: it gets the guard's answer for any non-/ws path, a redirect
	// to the login page. A client reads any non-2xx as "nothing to clean up".
	if r := f.unpair(gone.Credential); r.Status() != http.StatusFound {
		t.Fatalf("second unpair: %d, want the guard's 302 to /login", r.Status())
	}
	if r := f.get("/ws", keep.Credential); r.Status() != http.StatusOK {
		t.Fatalf("the other device lost access: %d", r.Status())
	}
	if r := f.unpair("the-real-password"); r.Status() != http.StatusBadRequest {
		t.Fatalf("unpair with the password: %d, want 400", r.Status())
	}
	session := loginReply(t, f.login(f.mint(t, "").Token, nil, true)).Session
	if r := f.unpair(session); r.Status() != http.StatusBadRequest {
		t.Fatalf("unpair with a session: %d, want 400", r.Status())
	}
}

// The kinds do not cross at the guard: a device grant presented as a peer
// credential on /peer/v1 is accepted only because a device grant opens what a
// session does (sessions reach those routes too), and a peer's unpair cannot
// be used to revoke a device grant.
func TestDeviceGrantIsNotAPeerGrant(t *testing.T) {
	f := newGrantor(t)
	dev := loginReply(t, f.login(f.mint(t, "").Token, ptr("phone"), true))

	if r := f.get(peersync.PathHello, dev.Credential); r.Status() != http.StatusOK {
		t.Fatalf("device grant on a peer route: %d, want 200 (as a session would be)", r.Status())
	}
	resp := f.server.Request(http.MethodPost, peersync.PathUnpair,
		[]rweb.Header{{Key: "Authorization", Value: "Bearer " + dev.Credential}}, nil)
	if resp.Status() != http.StatusBadRequest {
		t.Fatalf("peer unpair with a device grant: %d, want 400", resp.Status())
	}
	if r := f.get("/ws", dev.Credential); r.Status() != http.StatusOK {
		t.Fatal("peer unpair revoked a device grant")
	}
}
