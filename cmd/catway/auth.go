//go:build ghostty

package main

import (
	"html"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/rohanthewiz/rweb"

	"github.com/rohanthewiz/cats/internal/dlog"
	"github.com/rohanthewiz/cats/internal/gwauth"
	"github.com/rohanthewiz/cats/internal/peergrant"
	"github.com/rohanthewiz/cats/internal/peersync"
	"github.com/rohanthewiz/cats/wire"
)

// resolveSecret returns the shared access secret: the --password flag, else
// the CATS_PASSWORD env, else a freshly generated one (generated=true so the
// caller logs it for the operator to use).
func resolveSecret(flagVal string) (secret string, generated bool, err error) {
	if flagVal != "" {
		return flagVal, false, nil
	}
	if env := os.Getenv("CATS_PASSWORD"); env != "" {
		return env, false, nil
	}
	secret, err = gwauth.GenerateSecret()
	return secret, true, err
}

// resolvePushToken returns the push webhook's bearer credential, from the
// environment only. Like CATS_PASSWORD it is deliberately unreadable from
// config.json — and here the reason is sharper: config.set marshals the whole
// config struct back to disk, so a token field would write a secret the
// operator carefully kept in their environment into a file the first time they
// changed a theme colour. An empty result simply sends no Authorization header,
// which is correct for a plain ntfy topic.
func resolvePushToken() string { return os.Getenv("CATS_PUSH_TOKEN") }

// authGuard enforces WS10 access control for the catway: an unauthenticated
// browser is bounced to /login, where it exchanges the shared secret for an
// HMAC-signed session cookie; a headless client presents the secret as a
// bearer token. The WebSocket upgrade additionally requires a same-origin
// request. A nil *authGuard means auth is disabled (--auth none) and no
// middleware is installed.
type authGuard struct {
	a              *gwauth.Authenticator
	secure         bool     // set the session cookie Secure (server is serving TLS)
	allowedOrigins []string // extra WS Origins accepted beyond same-origin (gwauth.OriginOK)
	// grants is the durable grant table (internal/peergrant), holding both
	// kinds: peer grants, accepted on the /peer/v1/* routes only
	// (peergrants.go), and device grants, accepted wherever a session is
	// (devicegrants.go). nil when it could not be opened: then a peer gets in
	// only with the shared secret and a phone gets a session, exactly as before
	// grants existed.
	grants *peergrant.Store
	// sockets records which /ws connections a device grant admitted, so a
	// revoke closes them at once instead of at their next reconnect
	// (grantsockets.go). Built with grants (attachGrants), and shared, like
	// grants, by the LAN guard's copy of this struct. nil when grants is.
	sockets *grantSockets
}

// attachGrants gives the guard its grant table and the open-socket registry
// that watches the table's revokes. One call, so no guard ends up with a
// table whose revokes leave sockets open.
func (g *authGuard) attachGrants(s *peergrant.Store) {
	g.grants = s
	g.sockets = newGrantSockets(s)
}

// middleware gates every request. Public paths (/login, /favicon.ico) pass
// through; everything else needs a valid session cookie or bearer token, and
// /ws also needs a same-origin Origin. Browser navigations without auth are
// redirected to /login; API/WS calls get a 401 so they fail fast.
func (g *authGuard) middleware(ctx rweb.Context) error {
	path := ctx.Request().Path()
	if path == "/login" || path == "/favicon.ico" {
		return ctx.Next()
	}
	// The notification-action callback carries its own credential — a
	// single-use token for one button on one notification — and must be
	// reachable by a phone that holds no session and no password. It is public
	// HERE and authenticated THERE (notifyaction.go); a token that names no
	// live notification is refused, which with push.actions off is every token.
	if strings.HasPrefix(path, notifyActionPath) {
		return ctx.Next()
	}
	// Peer pairing is public in the same way and for the same reason: the
	// caller is a catway holding nothing yet but a single-use pairing token,
	// which the handler checks (peergrants.go).
	if path == peersync.PathPair {
		return ctx.Next()
	}
	if path == "/ws" {
		origin := ctx.Request().Header("Origin")
		if !gwauth.OriginOK(origin, ctx.Request().Host(), g.allowedOrigins) {
			return ctx.Status(http.StatusForbidden).WriteText("forbidden: cross-origin websocket")
		}
	}
	if deviceGrant, ok := g.authedBy(ctx); ok {
		if path == "/ws" && deviceGrant != "" {
			return g.serveDeviceSocket(ctx, deviceGrant)
		}
		return ctx.Next()
	}
	if g.peerAuthed(ctx, path) {
		return ctx.Next()
	}
	if path == "/ws" {
		return ctx.Status(http.StatusUnauthorized).WriteText("unauthorized")
	}
	return ctx.Redirect(http.StatusFound, "/login")
}

// authed reports whether the request carries valid credentials: the shared
// secret as a bearer token, a session token as a bearer token, a device grant
// as a bearer token, or a session cookie.
//
// The middle cases are the paired device (pair.go). A native client has no
// cookie jar, and the credential it redeemed a pairing token for is what it
// holds — so it presents that in the Authorization header. A session accepted
// there grants nothing new: the same value is already accepted from the cookie,
// and ValidSession still bounds it by signature and expiry. What it avoids is
// the alternative, which would be handing phones the shared secret.
//
// A device grant (devicegrants.go) is the durable form of that session, and is
// accepted exactly where the session is: it is what a phone holds instead of
// one, so it must open what one opens. It is accepted from the header only,
// never from a cookie; browsers keep sessions (wire.LoginFieldDevice says why).
// Check rejects anything without the catsdev_ prefix before hashing, so the
// password and session tokens ahead of it in this chain never reach the table,
// and a peer grant (catspeer_) fails it by kind: a peer cannot open a terminal
// by presenting its grant here.
func (g *authGuard) authed(ctx rweb.Context) bool {
	_, ok := g.authedBy(ctx)
	return ok
}

// authedBy is authed that also says which device grant admitted the request:
// its id, or "" when something else did (the password, a session, the
// cookie). middleware needs the id to cut the grant's socket on revoke.
func (g *authGuard) authedBy(ctx rweb.Context) (deviceGrant string, ok bool) {
	authorization := ctx.Request().Header("Authorization")
	if g.a.CheckBearer(authorization) {
		return "", true
	}
	if token, ok := gwauth.BearerToken(authorization); ok {
		now := time.Now()
		if g.a.ValidSession(token, now) {
			return "", true
		}
		if grant, ok := g.grants.Check(peergrant.KindDevice, token, now); ok {
			return grant.ID, true
		}
	}
	if cookie, err := ctx.GetCookie(gwauth.CookieName); err == nil {
		return "", g.a.ValidSession(cookie, time.Now())
	}
	return "", false
}

// serveDeviceSocket runs the /ws handler for a connection a device grant
// admitted, holding the connection under the grant while it lives so a
// revoke can close it (grantsockets.go has the flow and the race this
// re-check closes). ctx.Next() returns only when the socket has ended, which
// is what makes the deferred release correct.
func (g *authGuard) serveDeviceSocket(ctx rweb.Context, grantID string) error {
	release := g.sockets.hold(grantID, ctx.GetConn())
	defer release()
	if !g.grants.Live(peergrant.KindDevice, grantID) {
		return ctx.Status(http.StatusUnauthorized).WriteText("unauthorized")
	}
	return ctx.Next()
}

// peerAuthed reports whether the request carries a live peer grant AND is for
// a peer route. The path test is the whole of the grant's scoping: everything
// else the catway serves — /ws above all — goes through authed, which never
// consults the grant table, so a grant cannot open a terminal.
//
// peergrant.Store.Check rejects anything without the grant prefix before
// hashing, so the password and session tokens that make up ordinary traffic
// cost a string compare here, not a SHA-256.
func (g *authGuard) peerAuthed(ctx rweb.Context, path string) bool {
	if g.grants == nil || !strings.HasPrefix(path, peersync.PathPrefix) {
		return false
	}
	token, ok := gwauth.BearerToken(ctx.Request().Header("Authorization"))
	if !ok {
		return false
	}
	_, ok = g.grants.Check(peergrant.KindPeer, token, time.Now())
	return ok
}

// handleLoginGet renders the login form (already authenticated → straight to
// the app).
func (g *authGuard) handleLoginGet(ctx rweb.Context) error {
	if g.authed(ctx) {
		return ctx.Redirect(http.StatusFound, "/")
	}
	return ctx.WriteHTML(loginPage(""))
}

// handleLoginPost checks the submitted credential and, on success, issues a
// session. Failures re-render the form with a 401 so a probe can distinguish
// them.
//
// The credential is either the shared password or a device-pairing token
// (`catctl pair`), which is why this is the redemption point: pairing needed no
// new endpoint, only permission to spend a grant where a password would do. The
// order matters — the short circuit means submitting the real password never
// consumes somebody's outstanding pairing token.
//
// A browser gets the session as a cookie and a redirect into the app. A native
// client asking for JSON gets the credential in the body instead (a
// wire.LoginReply): it has no cookie jar, and scraping Set-Cookie out of a 303
// to rebuild it as a bearer header is a needless dance.
//
// A JSON client that also sends the device field (wire.LoginFieldDevice) asks
// for a durable device grant rather than a session (devicegrants.go, N-082).
// The field is ignored on the cookie path, so a browser always gets a session
// whatever it posts.
func (g *authGuard) handleLoginPost(ctx rweb.Context) error {
	form, _ := url.ParseQuery(string(ctx.Request().Body()))
	asJSON := wantsJSON(ctx.Request().Header("Accept"))

	credential, now := form.Get(wire.LoginFieldPassword), time.Now()
	var out loginOutcome
	if asJSON && form.Has(wire.LoginFieldDevice) {
		out = g.authorizeDeviceLogin(credential, form.Get(wire.LoginFieldDevice), now)
	} else {
		out = g.authorizeLogin(credential, now)
	}
	if !out.ok {
		if asJSON {
			return ctx.Status(http.StatusUnauthorized).
				WriteJSON(wire.LoginReply{Error: "invalid password or pairing token"})
		}
		return ctx.Status(http.StatusUnauthorized).WriteHTML(loginPage("Incorrect password."))
	}
	if asJSON {
		if out.grantID != "" {
			return ctx.WriteJSON(wire.LoginReply{Credential: out.credential, GrantID: out.grantID})
		}
		return ctx.WriteJSON(wire.LoginReply{Session: out.session, ExpiresAt: out.expires.Unix()})
	}
	cookie := &rweb.Cookie{
		Name:     gwauth.CookieName,
		Value:    out.session,
		Path:     "/",
		MaxAge:   int(g.a.TTL() / time.Second),
		HttpOnly: true,
		Secure:   g.secure,
		SameSite: rweb.SameSiteStrictMode,
	}
	if err := ctx.SetCookieWithOptions(cookie); err != nil {
		return ctx.Status(http.StatusInternalServerError).WriteText("failed to set session")
	}
	return ctx.Redirect(http.StatusSeeOther, "/")
}

// loginOutcome is what a submitted credential bought: either a session (with
// its expiry) or a device grant (credential and grantID). Everything is empty
// unless ok.
type loginOutcome struct {
	ok      bool
	session string
	expires time.Time
	// credential and grantID are set instead of session when a device grant
	// was minted (authorizeDeviceLogin).
	credential string
	grantID    string
}

// authorizeLogin decides whether a submitted credential grants a session, and
// mints it if so. It is separated from handleLoginPost because this is the whole
// of the security decision — the caller above it only chooses between a cookie
// and a JSON body — and because it is the seam the tests drive directly, with
// a fixed clock.
func (g *authGuard) authorizeLogin(credential string, now time.Time) loginOutcome {
	if _, ok := g.admit(credential, now); !ok {
		return loginOutcome{}
	}
	return g.sessionOutcome(now)
}

// authorizeDeviceLogin is authorizeLogin for a client that asked for a device
// grant: the same admission, then a durable credential from the grant table
// instead of a session. name is what the device calls itself, kept as the
// grant's holder; the label, if the operator gave one, came with the pairing
// code (`catctl pair device <label>`).
//
// The device gets in even when no grant can be minted (no table, or a write
// that failed). By then the pairing code is spent, and refusing would cost the
// operator a fresh code for a failure that is not the device's. It gets a
// session instead, the reply shape tells it so (no grant id), and the log says
// why. That is exactly what it would have got before device grants existed.
//
// A password login that asks for a grant gets one too. The password already
// reaches everything, and the phone is better off holding a credential that
// can be revoked on its own than one that ends at the next restart and sends
// its owner back to typing the password.
func (g *authGuard) authorizeDeviceLogin(credential, name string, now time.Time) loginOutcome {
	label, ok := g.admit(credential, now)
	if !ok {
		return loginOutcome{}
	}
	if g.grants == nil {
		dlog.Warnf("catway: device login got a session, not a grant: %s", peerGrantsUnavailable)
		return g.sessionOutcome(now)
	}
	cred, grant, err := g.grants.Mint(peergrant.KindDevice, label, name, now)
	if err != nil {
		dlog.Errorf("catway: device login got a session, not a grant: %v", err)
		return g.sessionOutcome(now)
	}
	log.Printf("catway: issued device grant %s (%s)", grant.ID, grantWho(grant))
	return loginOutcome{ok: true, credential: cred, grantID: grant.ID}
}

// admit is the admission half both logins share: the shared password, or a
// live device pairing code (which is spent). label is the code's operator
// label, "" for the password.
//
// The short circuit is load-bearing: submitting the real password must never
// consume somebody's outstanding pairing grant.
func (g *authGuard) admit(credential string, now time.Time) (label string, ok bool) {
	if g.a.CheckSecret(credential) {
		return "", true
	}
	return g.a.RedeemDevicePairToken(credential, now)
}

// sessionOutcome mints an ordinary session.
func (g *authGuard) sessionOutcome(now time.Time) loginOutcome {
	return loginOutcome{ok: true, session: g.a.IssueSession(now), expires: now.Add(g.a.TTL())}
}

// wantsJSON reports whether the caller asked for a JSON response body. Matching
// on a substring rather than parsing the Accept header's q-values is deliberate:
// a browser's Accept always leads with text/html, and the only caller that names
// application/json here is one that constructed the header itself.
func wantsJSON(accept string) bool {
	return strings.Contains(accept, "application/json")
}

// loginPage renders the login form, optionally with an error banner. The page
// is self-contained (no external assets) so it works before any auth.
func loginPage(errMsg string) string {
	banner := ""
	if errMsg != "" {
		banner = `<p class="err">` + html.EscapeString(errMsg) + `</p>`
	}
	return `<!DOCTYPE html>
<html lang="en"><head>
<meta charset="utf-8"/>
<meta name="viewport" content="width=device-width, initial-scale=1"/>
<title>Cats Mux · sign in</title>
<style>
  html,body{margin:0;height:100%;background:#181818;color:#d4d4d4;
    font-family:ui-monospace,"SF Mono",Menlo,Consolas,monospace;
    display:flex;align-items:center;justify-content:center;}
  form{background:#202020;border:1px solid #333;border-radius:8px;padding:28px 26px;
    width:300px;box-shadow:0 4px 20px rgba(0,0,0,.5);}
  h1{font-size:16px;margin:0 0 4px;color:#e8e8e8;}
  p.sub{font-size:12px;color:#888;margin:0 0 18px;}
  label{display:block;font-size:12px;color:#aaa;margin:0 0 6px;}
  input{width:100%;box-sizing:border-box;padding:9px 10px;font-size:14px;
    background:#141414;color:#e8e8e8;border:1px solid #3a3a3a;border-radius:5px;
    font-family:inherit;}
  input:focus{outline:none;border-color:#5b9dff;}
  button{margin-top:16px;width:100%;padding:9px;font-size:14px;cursor:pointer;
    background:#2f68c8;color:#fff;border:none;border-radius:5px;font-family:inherit;}
  button:hover{background:#3a78e0;}
  p.err{color:#ff6b6b;font-size:12px;margin:0 0 14px;}
</style></head><body>
<form method="post" action="/login">
  <h1>cats catway</h1>
  <p class="sub">Enter the access password to continue.</p>
  ` + banner + `
  <label for="password">Password</label>
  <input id="password" name="password" type="password" autofocus autocomplete="current-password"/>
  <button type="submit">Sign in</button>
</form>
</body></html>`
}
